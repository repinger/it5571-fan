// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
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

type strictString string

func (s *strictString) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" {
		return errors.New("must be a string (quote numeric values in YAML)")
	}
	stripped := strings.TrimSpace(value.Value)
	if stripped == "" {
		return errors.New("must not be empty")
	}
	*s = strictString(stripped)
	return nil
}

type strictInt int64

func (n *strictInt) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode || value.ShortTag() != yamlTagInt {
		return errors.New("must be an integer")
	}
	var v int64
	if err := value.Decode(&v); err != nil {
		return fmt.Errorf("invalid integer %q", value.Value)
	}
	*n = strictInt(v)
	return nil
}

type strictPositiveFloat float64

func (f *strictPositiveFloat) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return errors.New("must be a number")
	}
	if tag := value.ShortTag(); tag != yamlTagInt && tag != "!!float" {
		return errors.New("must be a number")
	}
	var v float64
	if err := value.Decode(&v); err != nil || !isPositiveFinite(v) {
		return errors.New("must be a finite number > 0")
	}
	*f = strictPositiveFloat(v)
	return nil
}

type rawConfigFile struct {
	Platforms []rawPlatform `yaml:"platforms"`
}

type rawPlatform struct {
	Name     *strictString            `yaml:"name"`
	Match    map[string]*strictString `yaml:"match"`
	SIOPort  *strictInt               `yaml:"sio_port"`
	ChipID   *strictInt               `yaml:"chip_id"`
	DCRMax   *strictInt               `yaml:"dcr_max"`
	TachNum  *strictInt               `yaml:"tach_num"`
	RefreshS *strictPositiveFloat     `yaml:"refresh_s"`
	Fans     []rawFan                 `yaml:"fans"`
}

type rawFan struct {
	Name *strictString `yaml:"name"`
	DCR  *strictInt    `yaml:"dcr"`
	Tach *strictInt    `yaml:"tach"`
}

func decodeSingleYAML(path string, data []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%s must be a mapping", path)
		}
		return fmt.Errorf("%s: %w", path, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return fmt.Errorf("%s must contain a single YAML document", path)
	} else if !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// LoadPlatforms loads and validates platform profiles from a YAML file.
func LoadPlatforms(path string) ([]PlatformConfig, error) {
	//nolint:gosec // G304: config path is explicitly selected by --config or config discovery.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var raw rawConfigFile
	if err := decodeSingleYAML(path, data, &raw); err != nil {
		return nil, err
	}
	if len(raw.Platforms) == 0 {
		return nil, fmt.Errorf("%s: 'platforms' must be a non-empty list", path)
	}

	platforms := make([]PlatformConfig, 0, len(raw.Platforms))
	seenNames := make(map[string]struct{}, len(raw.Platforms))
	for idx, entry := range raw.Platforms {
		profile, buildErr := entry.build(fmt.Sprintf("platforms[%d]", idx))
		if buildErr != nil {
			return nil, buildErr
		}
		if _, dup := seenNames[profile.Name]; dup {
			return nil, fmt.Errorf("%s: duplicate platform name %q", path, profile.Name)
		}
		seenNames[profile.Name] = struct{}{}
		platforms = append(platforms, profile)
	}
	return platforms, nil
}

func intInRange(v *strictInt, def, lo, hi int64, ctx string) (int64, error) {
	if v == nil {
		return def, nil
	}
	val := int64(*v)
	if val < lo || val > hi {
		return 0, fmt.Errorf("%s must be in %d..0x%x, got %d", ctx, lo, hi, val)
	}
	return val, nil
}

func (r rawPlatform) build(ctx string) (PlatformConfig, error) {
	if r.Name == nil {
		return PlatformConfig{}, fmt.Errorf("%s missing required key \"name\"", ctx)
	}
	name := string(*r.Name)
	pCtx := fmt.Sprintf("platform %q", name)

	match, err := buildMatch(r.Match, pCtx+".match")
	if err != nil {
		return PlatformConfig{}, err
	}
	fans, err := buildFans(r.Fans, pCtx+".fans")
	if err != nil {
		return PlatformConfig{}, err
	}
	sioPort, err := intInRange(r.SIOPort, int64(DefaultSIOPort), 0, AddrMax-1, pCtx+".sio_port")
	if err != nil {
		return PlatformConfig{}, err
	}
	chipID, err := intInRange(r.ChipID, int64(DefaultChipID), 0, AddrMax, pCtx+".chip_id")
	if err != nil {
		return PlatformConfig{}, err
	}
	dcrMax, err := intInRange(r.DCRMax, int64(DefaultDCRMax), 1, ByteMax, pCtx+".dcr_max")
	if err != nil {
		return PlatformConfig{}, err
	}
	tachNum, err := intInRange(r.TachNum, DefaultTachNum, 1, math.MaxInt64, pCtx+".tach_num")
	if err != nil {
		return PlatformConfig{}, err
	}
	refreshS := DefaultRefreshS
	if r.RefreshS != nil {
		refreshS = float64(*r.RefreshS)
	}

	return PlatformConfig{
		Name:     name,
		Match:    match,
		SIOPort:  uint16(sioPort), //nolint:gosec // G115: bounded by intInRange [0, AddrMax-1].
		ChipID:   uint16(chipID),  //nolint:gosec // G115: bounded by intInRange [0, AddrMax].
		DCRMax:   uint8(dcrMax),   //nolint:gosec // G115: bounded by intInRange [1, ByteMax].
		TachNum:  tachNum,
		RefreshS: refreshS,
		Fans:     fans,
	}, nil
}

func buildMatch(raw map[string]*strictString, ctx string) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s must not be empty", ctx)
	}
	allowed := allowedDMIKeys()
	var unknown []string
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
			continue
		}
		if v == nil {
			return nil, fmt.Errorf("%s.%s must be a non-empty string", ctx, k)
		}
		out[k] = string(*v)
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, fmt.Errorf("%s has unknown keys: %s", ctx, strings.Join(unknown, ", "))
	}
	return out, nil
}

func buildFans(raw []rawFan, ctx string) ([]FanConfig, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s must be a non-empty list", ctx)
	}
	fans := make([]FanConfig, 0, len(raw))
	for i, entry := range raw {
		fanCtx := fmt.Sprintf("%s[%d]", ctx, i)
		if entry.DCR == nil || entry.Tach == nil {
			return nil, fmt.Errorf("%s requires 'dcr' and 'tach'", fanCtx)
		}
		dcr, err := intInRange(entry.DCR, 0, 0, AddrMax, fanCtx+".dcr")
		if err != nil {
			return nil, err
		}
		// tach reads lsb_addr and lsb_addr + 1, so max base address is AddrMax - 1.
		tach, err := intInRange(entry.Tach, 0, 0, AddrMax-1, fanCtx+".tach")
		if err != nil {
			return nil, err
		}
		name := fmt.Sprintf("fan%d", i+1)
		if entry.Name != nil {
			name = string(*entry.Name)
		}
		fans = append(fans, FanConfig{
			Name: name,
			DCR:  uint16(dcr),  //nolint:gosec // G115: bounded by intInRange [0, AddrMax].
			Tach: uint16(tach), //nolint:gosec // G115: bounded by intInRange [0, AddrMax-1].
		})
	}
	return fans, nil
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
	for _, key := range slices.Sorted(maps.Keys(allowedDMIKeys())) {
		data, readErr := root.ReadFile(key)
		if readErr != nil {
			continue
		}
		if text := strings.TrimSpace(string(data)); text != "" {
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
		for _, k := range slices.Sorted(maps.Keys(dmi)) {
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
