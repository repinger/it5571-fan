// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Default hardware parameters, numeric limits, and system paths.
const (
	// DefaultSIOPort is the default x86 Super I/O index port.
	DefaultSIOPort uint16 = 0x4E
	// DefaultChipID is the default expected ITE Super I/O chip identifier.
	DefaultChipID uint16 = 0x5571
	// DefaultDCRMax is the default maximum EC duty-cycle register value.
	DefaultDCRMax uint8 = 0x7F
	// DefaultTachNum is the default tachometer numerator for RPM conversion.
	DefaultTachNum int64 = 2156250
	// DefaultRefreshS is the default hold-loop register refresh interval (s).
	DefaultRefreshS float64 = 0.01

	// ByteMax is the maximum value of an unsigned 8-bit register.
	ByteMax = 0xFF
	// AddrMax is the maximum 16-bit EC address.
	AddrMax = 0xFFFF
	// TachMaxRaw is the sentinel tachometer value indicating 0 RPM.
	TachMaxRaw = 0xFFFF
	// PWMMax is the maximum user-facing PWM duty value.
	PWMMax = 255

	// DMIDir is the default Linux sysfs directory containing DMI fields.
	DMIDir = "/sys/class/dmi/id"
	// SystemConfigPath is the fallback system-wide platform config path.
	SystemConfigPath = "/etc/it5571-fan/platforms.yaml"

	yamlTagInt = "!!int"
	keyName    = "name"
)

func allowedDMIKeys() map[string]struct{} {
	return map[string]struct{}{
		"sys_vendor":      {},
		"product_name":    {},
		"product_version": {},
		"board_name":      {},
		"board_vendor":    {},
		"bios_version":    {},
	}
}

func rootKeys() map[string]struct{} {
	return map[string]struct{}{
		"platforms": {},
	}
}

func platformKeys() map[string]struct{} {
	return map[string]struct{}{
		keyName:     {},
		"match":     {},
		"sio_port":  {},
		"chip_id":   {},
		"dcr_max":   {},
		"tach_num":  {},
		"refresh_s": {},
		"fans":      {},
	}
}

func fanKeys() map[string]struct{} {
	return map[string]struct{}{
		keyName: {},
		"dcr":   {},
		"tach":  {},
	}
}

// FanConfig defines the EC register layout for a single fan channel.
type FanConfig struct {
	Name string
	DCR  uint16
	Tach uint16
}

// PlatformConfig holds a validated hardware profile loaded from YAML.
type PlatformConfig struct {
	Name     string
	Match    map[string]string
	SIOPort  uint16
	ChipID   uint16
	DCRMax   uint8
	TachNum  int64
	RefreshS float64
	Fans     []FanConfig
}

func decodeSingleYAMLDoc(path string, data []byte) (*yaml.Node, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s must be a mapping", path)
		}
		return nil, err
	}
	var extra yaml.Node
	err := dec.Decode(&extra)
	if err == nil {
		return nil, fmt.Errorf("%s must contain a single YAML document", path)
	}
	if !errors.Is(err, io.EOF) {
		return nil, err
	}
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0], nil
	}
	return nil, fmt.Errorf("%s must be a mapping", path)
}

// LoadPlatforms loads and validates platform profiles from a YAML file.
func LoadPlatforms(path string) ([]PlatformConfig, error) {
	//nolint:gosec // G304: config path is explicitly selected by --config or config discovery.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rootNode, err := decodeSingleYAMLDoc(path, data)
	if err != nil {
		return nil, err
	}
	root, err := asMapping(rootNode, path)
	if err != nil {
		return nil, err
	}
	if keyErr := checkKeys(root, rootKeys(), path); keyErr != nil {
		return nil, keyErr
	}

	rawPlatforms, ok := root["platforms"]
	if !ok {
		return nil, fmt.Errorf("%s: 'platforms' must be a non-empty list", path)
	}
	rawPlatforms = derefAlias(rawPlatforms)
	if rawPlatforms == nil || rawPlatforms.Kind != yaml.SequenceNode || len(rawPlatforms.Content) == 0 {
		return nil, fmt.Errorf("%s: 'platforms' must be a non-empty list", path)
	}

	platforms := make([]PlatformConfig, 0, len(rawPlatforms.Content))
	seenNames := make(map[string]struct{}, len(rawPlatforms.Content))
	for idx, item := range rawPlatforms.Content {
		profile, parseErr := parsePlatform(item, fmt.Sprintf("platforms[%d]", idx))
		if parseErr != nil {
			return nil, parseErr
		}
		if _, dup := seenNames[profile.Name]; dup {
			return nil, fmt.Errorf("%s: duplicate platform name %q", path, profile.Name)
		}
		seenNames[profile.Name] = struct{}{}
		platforms = append(platforms, profile)
	}
	return platforms, nil
}

// DefaultConfigPaths returns candidate platforms.yaml paths in lookup order:
// next to the resolved executable, then SystemConfigPath.
func DefaultConfigPaths() []string {
	paths := make([]string, 0, 2)
	if exe, err := os.Executable(); err == nil {
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		paths = append(paths, filepath.Join(filepath.Dir(exe), "platforms.yaml"))
	}
	paths = append(paths, SystemConfigPath)
	return paths
}

// FindConfigPath returns the explicit config path or the first existing
// default file.
func FindConfigPath(explicit *string, defaults ...string) (string, error) {
	if explicit != nil {
		return *explicit, nil
	}
	candidates := defaults
	if len(candidates) == 0 {
		candidates = DefaultConfigPaths()
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("no platforms.yaml found (searched: %s)", strings.Join(candidates, ", "))
}

func readRootFile(root *os.Root, name string) ([]byte, error) {
	// Use Open+ReadAll rather than (*os.Root).ReadFile to stay compatible with go 1.24.
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	//nolint:errcheck,gosec // G104: read-only sysfs file close error cannot affect read bytes.
	defer func() { _ = f.Close() }()
	return io.ReadAll(f)
}

// ReadDMI reads non-empty stripped values for allowed DMI keys from dmiDir.
func ReadDMI(dmiDir string) map[string]string {
	dmi := make(map[string]string)
	// Restrict reads to dmiDir to prevent symlink or path escape.
	root, err := os.OpenRoot(dmiDir)
	if err != nil {
		return dmi
	}
	//nolint:errcheck,gosec // G104: read-only directory fd close error cannot affect collected DMI fields.
	defer func() { _ = root.Close() }()
	for _, key := range sortedKeys(allowedDMIKeys()) {
		data, readErr := readRootFile(root, key)
		if readErr != nil {
			continue
		}
		text := strings.TrimSpace(string(data))
		if text != "" {
			dmi[key] = text
		}
	}
	return dmi
}

// ResolvePlatform selects a platform profile by explicit name or exact DMI
// match.
func ResolvePlatform(platforms []PlatformConfig, profileName *string, dmiDir string) (PlatformConfig, error) {
	if profileName != nil {
		for _, profile := range platforms {
			if profile.Name == *profileName {
				return profile, nil
			}
		}
		names := make([]string, len(platforms))
		for i, p := range platforms {
			names[i] = p.Name
		}
		return PlatformConfig{}, fmt.Errorf("unknown profile %q; available: %s", *profileName, strings.Join(names, ", "))
	}

	dmi := ReadDMI(dmiDir)
	var matches []PlatformConfig
	for _, profile := range platforms {
		if matchesDMI(profile.Match, dmi) {
			matches = append(matches, profile)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) > 1 {
		names := make([]string, len(matches))
		for i, p := range matches {
			names[i] = p.Name
		}
		return PlatformConfig{}, fmt.Errorf("multiple profiles match this machine: %s; pass --profile", strings.Join(names, ", "))
	}

	detected := "<none>"
	if len(dmi) > 0 {
		parts := make([]string, 0, len(dmi))
		for _, k := range sortedMapKeys(dmi) {
			parts = append(parts, fmt.Sprintf("%s=%q", k, dmi[k]))
		}
		detected = strings.Join(parts, ", ")
	}
	return PlatformConfig{}, fmt.Errorf(
		"unsupported platform (DMI: %s); add a profile to platforms.yaml or pass --profile <name>",
		detected,
	)
}

func matchesDMI(rule, dmi map[string]string) bool {
	for k, want := range rule {
		got, ok := dmi[k]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func optionalUint16(data map[string]*yaml.Node, key string, def uint16, lo, hi int64, pCtx string) (uint16, error) {
	n, ok := data[key]
	if !ok {
		return def, nil
	}
	val, err := asIntInRange(n, lo, hi, pCtx+"."+key)
	if err != nil {
		return 0, err
	}
	return uint16(val), nil //nolint:gosec // G115: callers pass hi <= AddrMax (0xFFFF).
}

func optionalUint8(data map[string]*yaml.Node, key string, def uint8, lo, hi int64, pCtx string) (uint8, error) {
	n, ok := data[key]
	if !ok {
		return def, nil
	}
	val, err := asIntInRange(n, lo, hi, pCtx+"."+key)
	if err != nil {
		return 0, err
	}
	return uint8(val), nil //nolint:gosec // G115: callers pass hi <= ByteMax (0xFF).
}

func optionalPositiveInt64(data map[string]*yaml.Node, key string, def int64, pCtx string) (int64, error) {
	n, ok := data[key]
	if !ok {
		return def, nil
	}
	n = derefAlias(n)
	if n == nil || n.Kind != yaml.ScalarNode || n.ShortTag() != yamlTagInt {
		return 0, fmt.Errorf("%s.%s must be a positive integer", pCtx, key)
	}
	val := def
	if err := n.Decode(&val); err != nil || val <= 0 {
		return 0, fmt.Errorf("%s.%s must be a positive integer", pCtx, key)
	}
	return val, nil
}

func optionalPositiveFloat(data map[string]*yaml.Node, key string, def float64, pCtx string) (float64, error) {
	n, ok := data[key]
	if !ok {
		return def, nil
	}
	return asPositiveFloat(n, pCtx+"."+key)
}

func parsePlatform(node *yaml.Node, ctx string) (PlatformConfig, error) {
	data, err := asMapping(node, ctx)
	if err != nil {
		return PlatformConfig{}, err
	}
	if keyErr := checkKeys(data, platformKeys(), ctx); keyErr != nil {
		return PlatformConfig{}, keyErr
	}
	for _, required := range []string{keyName, "match", "fans"} {
		if _, ok := data[required]; !ok {
			return PlatformConfig{}, fmt.Errorf("%s missing required key %q", ctx, required)
		}
	}

	name, err := asNonEmptyString(data[keyName], ctx+"."+keyName)
	if err != nil {
		return PlatformConfig{}, err
	}
	pCtx := fmt.Sprintf("platform %q", name)

	sioPort, err := optionalUint16(data, "sio_port", DefaultSIOPort, 0, AddrMax-1, pCtx)
	if err != nil {
		return PlatformConfig{}, err
	}
	chipID, err := optionalUint16(data, "chip_id", DefaultChipID, 0, AddrMax, pCtx)
	if err != nil {
		return PlatformConfig{}, err
	}
	dcrMax, err := optionalUint8(data, "dcr_max", DefaultDCRMax, 1, ByteMax, pCtx)
	if err != nil {
		return PlatformConfig{}, err
	}
	tachNum, err := optionalPositiveInt64(data, "tach_num", DefaultTachNum, pCtx)
	if err != nil {
		return PlatformConfig{}, err
	}
	refreshS, err := optionalPositiveFloat(data, "refresh_s", DefaultRefreshS, pCtx)
	if err != nil {
		return PlatformConfig{}, err
	}
	match, err := parseMatch(data["match"], pCtx+".match")
	if err != nil {
		return PlatformConfig{}, err
	}
	fans, err := parseFans(data["fans"], pCtx+".fans")
	if err != nil {
		return PlatformConfig{}, err
	}

	return PlatformConfig{
		Name:     name,
		Match:    match,
		SIOPort:  sioPort,
		ChipID:   chipID,
		DCRMax:   dcrMax,
		TachNum:  tachNum,
		RefreshS: refreshS,
		Fans:     fans,
	}, nil
}

func parseMatch(node *yaml.Node, ctx string) (map[string]string, error) {
	mapping, err := asMapping(node, ctx)
	if err != nil {
		return nil, err
	}
	if len(mapping) == 0 {
		return nil, fmt.Errorf("%s must not be empty", ctx)
	}
	if keyErr := checkKeys(mapping, allowedDMIKeys(), ctx); keyErr != nil {
		return nil, keyErr
	}
	out := make(map[string]string, len(mapping))
	for key, item := range mapping {
		val, strErr := asNonEmptyString(item, ctx+"."+key)
		if strErr != nil {
			return nil, strErr
		}
		out[key] = val
	}
	return out, nil
}

func parseFan(entry *yaml.Node, idx int, fanCtx string) (FanConfig, error) {
	data, err := asMapping(entry, fanCtx)
	if err != nil {
		return FanConfig{}, err
	}
	if keyErr := checkKeys(data, fanKeys(), fanCtx); keyErr != nil {
		return FanConfig{}, keyErr
	}
	dcrNode, hasDCR := data["dcr"]
	tachNode, hasTach := data["tach"]
	if !hasDCR || !hasTach {
		return FanConfig{}, fmt.Errorf("%s requires 'dcr' and 'tach'", fanCtx)
	}
	name := fmt.Sprintf("fan%d", idx+1)
	if nameNode, ok := data[keyName]; ok {
		name, err = asNonEmptyString(nameNode, fanCtx+"."+keyName)
		if err != nil {
			return FanConfig{}, err
		}
	}
	dcr, err := asIntInRange(dcrNode, 0, AddrMax, fanCtx+".dcr")
	if err != nil {
		return FanConfig{}, err
	}
	// tach reads lsb_addr and lsb_addr + 1, so max base address is AddrMax - 1.
	tach, err := asIntInRange(tachNode, 0, AddrMax-1, fanCtx+".tach")
	if err != nil {
		return FanConfig{}, err
	}
	return FanConfig{
		Name: name,
		DCR:  uint16(dcr),  //nolint:gosec // G115: bounded by asIntInRange [0, AddrMax].
		Tach: uint16(tach), //nolint:gosec // G115: bounded by asIntInRange [0, AddrMax-1].
	}, nil
}

func parseFans(node *yaml.Node, ctx string) ([]FanConfig, error) {
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.SequenceNode || len(node.Content) == 0 {
		return nil, fmt.Errorf("%s must be a non-empty list", ctx)
	}
	fans := make([]FanConfig, 0, len(node.Content))
	for i, entry := range node.Content {
		fan, err := parseFan(entry, i, fmt.Sprintf("%s[%d]", ctx, i))
		if err != nil {
			return nil, err
		}
		fans = append(fans, fan)
	}
	return fans, nil
}

func derefAlias(node *yaml.Node) *yaml.Node {
	for range 64 {
		if node == nil || node.Kind != yaml.AliasNode {
			return node
		}
		node = node.Alias
	}
	return nil
}

func asMapping(node *yaml.Node, ctx string) (map[string]*yaml.Node, error) {
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s must be a mapping", ctx)
	}
	out := make(map[string]*yaml.Node, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode := derefAlias(node.Content[i])
		if keyNode == nil || keyNode.Kind != yaml.ScalarNode || keyNode.ShortTag() != "!!str" {
			got := "<invalid>"
			if keyNode != nil {
				got = fmt.Sprintf("%q", keyNode.Value)
			}
			return nil, fmt.Errorf("%s keys must be strings, got %s", ctx, got)
		}
		if _, dup := out[keyNode.Value]; dup {
			return nil, fmt.Errorf("%s has duplicate key %q", ctx, keyNode.Value)
		}
		out[keyNode.Value] = node.Content[i+1]
	}
	return out, nil
}

func checkKeys(data map[string]*yaml.Node, allowed map[string]struct{}, ctx string) error {
	var unknown []string
	for k := range data {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return fmt.Errorf("%s has unknown keys: %s", ctx, strings.Join(unknown, ", "))
	}
	return nil
}

func asNonEmptyString(node *yaml.Node, ctx string) (string, error) {
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.ShortTag() != "!!str" {
		return "", fmt.Errorf("%s must be a string (quote numeric values in YAML)", ctx)
	}
	stripped := strings.TrimSpace(node.Value)
	if stripped == "" {
		return "", fmt.Errorf("%s must not be empty", ctx)
	}
	return stripped, nil
}

func asIntInRange(node *yaml.Node, lo, hi int64, ctx string) (int64, error) {
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode || node.ShortTag() != yamlTagInt {
		return 0, fmt.Errorf("%s must be an integer", ctx)
	}
	var val int64
	if err := node.Decode(&val); err != nil {
		return 0, fmt.Errorf("%s must be in %d..0x%x, got %s", ctx, lo, hi, node.Value)
	}
	if val < lo || val > hi {
		return 0, fmt.Errorf("%s must be in %d..0x%x, got %d", ctx, lo, hi, val)
	}
	return val, nil
}

func asPositiveFloat(node *yaml.Node, ctx string) (float64, error) {
	node = derefAlias(node)
	if node == nil || node.Kind != yaml.ScalarNode {
		return 0, fmt.Errorf("%s must be a number", ctx)
	}
	tag := node.ShortTag()
	if tag != yamlTagInt && tag != "!!float" {
		return 0, fmt.Errorf("%s must be a number", ctx)
	}
	var val float64
	if err := node.Decode(&val); err != nil {
		return 0, fmt.Errorf("%s must be a finite number > 0", ctx)
	}
	if math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, fmt.Errorf("%s must be a finite number > 0", ctx)
	}
	return val, nil
}

func sortedKeys(m map[string]struct{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
