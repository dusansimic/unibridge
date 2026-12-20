// SPDX-License-Identifier: BSD-2-Clause

package class

// ParseSystemCfg splits system_cfg by key prefix and parses the switch and system parts.
// It also applies FilterProtected.
func ParseSystemCfg(raw string, uc UnitContext) (*Parsed, error) {
	// TODO(stage2): implement.
	_, _ = raw, uc
	return &Parsed{}, nil
}
