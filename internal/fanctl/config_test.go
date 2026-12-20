// SPDX-License-Identifier: GPL-2.0-only

package fanctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeDMI(t *testing.T, fields map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for k, v := range fields {
		if err := os.WriteFile(filepath.Join(dir, k), []byte(v+"\n"), 0o600); err != nil {
			t.Fatalf("write DMI %s: %v", k, err)
		}
	}
	return dir
}

func makePlatform(sioPort uint16) PlatformConfig {
	fans := make([]FanConfig, 2)
	for i := range 2 {
		fans[i] = FanConfig{
			Name: "fan" + string(rune('1'+i)),
			DCR:  uint16(0x1804 + i),
			Tach: uint16(0x181E + i*2),
		}
	}
	return PlatformConfig{
		Name:     "test-board",
		Match:    map[string]string{"sys_vendor": "ACME", "board_name": "TEST1"},
		SIOPort:  sioPort,
		ChipID:   0x5571,
		DCRMax:   DefaultDCRMax,
		TachNum:  DefaultTachNum,
		RefreshS: DefaultRefreshS,
		Fans:     fans,
	}
}

func repoPlatformsYAML(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "platforms.yaml")
}

func TestRepoPlatformsYAMLLoadsAndMatchesLenovo(t *testing.T) {
	platforms, err := LoadPlatforms(repoPlatformsYAML(t))
	if err != nil {
		t.Fatalf("LoadPlatforms: %v", err)
	}
	if len(platforms) != 1 {
		t.Fatalf("expected 1 platform, got %d", len(platforms))
	}
	dmi := makeDMI(t, map[string]string{
		"sys_vendor":   "LENOVO",
		"board_name":   "LNVNB161216",
		"product_name": "83AL",
	})
	profile, err := ResolvePlatform(platforms, nil, dmi)
	if err != nil {
		t.Fatalf("ResolvePlatform: %v", err)
	}
	if profile.Name != "lenovo-ideapad-pro-5-14irh8" {
		t.Fatalf("unexpected name: %q", profile.Name)
	}
	if len(profile.Fans) != 2 {
		t.Fatalf("expected 2 fans, got %d", len(profile.Fans))
	}
	if profile.Fans[0].DCR != 0x1804 || profile.Fans[1].Tach != 0x1820 {
		t.Fatalf("unexpected fan layout: %+v", profile.Fans)
	}
}

func TestUnmatchedDMIRefusesByDefault(t *testing.T) {
	platforms, err := LoadPlatforms(repoPlatformsYAML(t))
	if err != nil {
		t.Fatalf("LoadPlatforms: %v", err)
	}
	dmi := makeDMI(t, map[string]string{"sys_vendor": "OTHER", "board_name": "XYZ"})
	_, err = ResolvePlatform(platforms, nil, dmi)
	if err == nil || !strings.Contains(err.Error(), "unsupported platform") {
		t.Fatalf("expected unsupported platform error, got %v", err)
	}

	name := "lenovo-ideapad-pro-5-14irh8"
	override, err := ResolvePlatform(platforms, &name, dmi)
	if err != nil {
		t.Fatalf("override ResolvePlatform: %v", err)
	}
	if override.Name != name {
		t.Fatalf("unexpected override name: %q", override.Name)
	}
}

func TestUnknownAndEmptyProfileRejected(t *testing.T) {
	platforms, err := LoadPlatforms(repoPlatformsYAML(t))
	if err != nil {
		t.Fatalf("LoadPlatforms: %v", err)
	}
	dmi := makeDMI(t, map[string]string{
		"sys_vendor":   "LENOVO",
		"board_name":   "LNVNB161216",
		"product_name": "83AL",
	})
	for _, name := range []string{"missing", ""} {
		n := name
		if _, err := ResolvePlatform(platforms, &n, dmi); err == nil {
			t.Fatalf("expected error for profile %q", name)
		}
	}
}

func TestAmbiguousDMIMatchRejected(t *testing.T) {
	p1 := makePlatform(0x4E)
	p2 := p1
	p2.Name = "test-board-2"
	p2.Match = map[string]string{"sys_vendor": "ACME"}
	dmi := makeDMI(t, map[string]string{"sys_vendor": "ACME", "board_name": "TEST1"})
	_, err := ResolvePlatform([]PlatformConfig{p1, p2}, nil, dmi)
	if err == nil || !strings.Contains(err.Error(), "multiple profiles match") {
		t.Fatalf("expected multiple profiles error, got %v", err)
	}
}

func TestInvalidYAMLSchemasRejected(t *testing.T) {
	badConfigs := []struct {
		name    string
		content string
	}{
		{"empty_file", ""},
		{"empty_platforms", "platforms: []\n"},
		{"missing_platforms", "other: []\n"},
		{"multi_doc", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n---\nplatforms: []\n"},
		{"unknown_root_key", "platforms: []\nextra: 1\n"},
		{"unknown_platform_key", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    typo_key: 1\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"unknown_match_key", "platforms:\n  - name: a\n    match: {../passwd: X}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"empty_match", "platforms:\n  - name: a\n    match: {}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"numeric_match_val", "platforms:\n  - name: a\n    match: {product_name: 8300}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"blank_match_val", "platforms:\n  - name: a\n    match: {sys_vendor: '   '}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"bool_dcr_max", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    dcr_max: true\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"zero_dcr_max", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    dcr_max: 0\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"sio_port_max", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    sio_port: 0xffff\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"tach_max", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804, tach: 0xffff}]\n"},
		{"missing_tach", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804}]\n"},
		{"empty_fans", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    fans: []\n"},
		{"tach_num_zero", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    tach_num: 0\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"tach_num_float", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    tach_num: 1.5\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"tach_num_bool", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    tach_num: true\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"refresh_nan", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    refresh_s: .nan\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"refresh_inf", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    refresh_s: .inf\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"refresh_zero", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    refresh_s: 0\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"refresh_str", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    refresh_s: '0.01'\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"duplicate_name", "platforms:\n  - name: a\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n  - name: a\n    match: {sys_vendor: Y}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"duplicate_key", "platforms:\n  - name: a\n    name: b\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"non_string_key", "platforms:\n  - name: a\n    123: foo\n    match: {sys_vendor: X}\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
		{"missing_required", "platforms:\n  - name: a\n    fans: [{dcr: 0x1804, tach: 0x181e}]\n"},
	}
	dir := t.TempDir()
	cfg := filepath.Join(dir, "platforms.yaml")
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(cfg, []byte(tc.content), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			if _, err := LoadPlatforms(cfg); err == nil {
				t.Fatalf("expected error for %s:\n%s", tc.name, tc.content)
			}
		})
	}
}

func TestOptionalDefaultsApplied(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "platforms.yaml")
	content := "platforms:\n" +
		"  - name: custom\n" +
		"    match: {sys_vendor: ACME}\n" +
		"    fans:\n" +
		"      - dcr: 0x1804\n" +
		"        tach: 0x181e\n"
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	platforms, err := LoadPlatforms(cfg)
	if err != nil {
		t.Fatalf("LoadPlatforms: %v", err)
	}
	p := platforms[0]
	if p.SIOPort != 0x4E || p.ChipID != 0x5571 || p.DCRMax != 0x7F || p.TachNum != 2156250 || p.RefreshS != 0.01 {
		t.Fatalf("unexpected defaults: %+v", p)
	}
	if p.Fans[0].Name != "fan1" {
		t.Fatalf("unexpected default fan name: %q", p.Fans[0].Name)
	}
}

func TestYAMLAliasesAndIntegerRefreshSupported(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "platforms.yaml")
	content := "platforms:\n" +
		"  - name: aliased\n" +
		"    match: &m {sys_vendor: ACME}\n" +
		"    refresh_s: 1\n" +
		"    fans:\n" +
		"      - dcr: 0x1804\n" +
		"        tach: 0x181e\n" +
		"  - name: second\n" +
		"    match: *m\n" +
		"    fans:\n" +
		"      - dcr: 0x1805\n" +
		"        tach: 0x1820\n"
	if err := os.WriteFile(cfg, []byte(content), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	platforms, err := LoadPlatforms(cfg)
	if err != nil {
		t.Fatalf("LoadPlatforms: %v", err)
	}
	if len(platforms) != 2 || platforms[0].RefreshS != 1.0 || platforms[1].Match["sys_vendor"] != "ACME" {
		t.Fatalf("unexpected platforms: %+v", platforms)
	}
}

func TestFindConfigPath(t *testing.T) {
	explicit := "/custom/path.yaml"
	got, err := FindConfigPath(&explicit)
	if err != nil || got != explicit {
		t.Fatalf("expected explicit %q, got %q err=%v", explicit, got, err)
	}

	dir := t.TempDir()
	subDir := filepath.Join(dir, "dir.yaml")
	if mkErr := os.Mkdir(subDir, 0o700); mkErr != nil {
		t.Fatalf("mkdir: %v", mkErr)
	}
	realCfg := filepath.Join(dir, "platforms.yaml")
	if writeErr := os.WriteFile(realCfg, []byte("platforms: []\n"), 0o600); writeErr != nil {
		t.Fatalf("write: %v", writeErr)
	}
	got, err = FindConfigPath(nil, subDir, filepath.Join(dir, "missing.yaml"), realCfg)
	if err != nil || got != realCfg {
		t.Fatalf("expected %q, got %q err=%v", realCfg, got, err)
	}

	_, err = FindConfigPath(nil, filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b.yaml"))
	if err == nil || !strings.Contains(err.Error(), "no platforms.yaml found") {
		t.Fatalf("expected not found error, got %v", err)
	}
}

func TestReadDMIFiltersAndTrims(t *testing.T) {
	dir := makeDMI(t, map[string]string{
		"sys_vendor": "  LENOVO \n",
		"board_name": "   ",
		"other_key":  "IGNORED",
	})
	dmi := ReadDMI(dir)
	if len(dmi) != 1 || dmi["sys_vendor"] != "LENOVO" {
		t.Fatalf("unexpected DMI map: %+v", dmi)
	}
}

func TestDefaultConfigPaths(t *testing.T) {
	paths := DefaultConfigPaths()
	if len(paths) < 1 || paths[len(paths)-1] != SystemConfigPath {
		t.Fatalf("unexpected DefaultConfigPaths: %v", paths)
	}
	for _, p := range paths {
		if filepath.Base(p) != "platforms.yaml" {
			t.Fatalf("expected platforms.yaml basename, got %q", p)
		}
	}
}
