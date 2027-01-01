package main

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
)

// Whole-degree/percent bins. The upper endpoint belongs to the next range,
// except that 100% is included. Neutral colors use H=0, S=0.
type hslRange struct {
	HMin, HMax, SMin, SMax, LMin, LMax int
}

func fullHSL() hslRange { return hslRange{HMax: 360, SMax: 100, LMax: 100} }

type hatchRule struct {
	bounds hslRange
	hex    string
	levels uint8 // Bit 0 is the lightest physical level (第 1 挡).
}

// Hatching and SVG depend only on bounds. Bitmap line art also needs the
// partition into physical pens, not their names, colors or selected levels.
type hslPalette struct {
	ranges []hslRange
	groups []int32
}

// Number a pen by its first active range. Keep the plain palette when
// every range has its own pen. Group labels reserve 0 and 1 for paper and
// uncovered ink, as in lineSeparation.
func (m *inkMapping) linePalette(previous *hslPalette) *hslPalette {
	first := make(map[string]int32)
	var groups []int32
	for i, r := range m.rules {
		id := int32(i + 2)
		if owner, ok := first[r.hex]; ok {
			if groups == nil {
				groups = make([]int32, len(m.rules)+2)
				for j := range groups {
					groups[j] = int32(j)
				}
			}
			groups[id] = owner
		} else {
			first[r.hex] = id
		}
	}
	if groups == nil {
		return m.palette
	}
	if previous != nil && slices.Equal(previous.groups, groups) && slices.Equal(previous.ranges, m.palette.ranges) {
		return previous
	}
	return &hslPalette{ranges: m.palette.ranges, groups: groups}
}

var emptyHSL = &hslPalette{}

func (p tracePixel) hsl() (h, s, l int) {
	r, g, b := int(p.r), int(p.g), int(p.b)
	hi, lo := max(r, g, b), min(r, g, b)
	sum, delta := hi+lo, hi-lo
	l = sum * 100 / 510
	if delta == 0 {
		return 0, 0, l
	}
	s = delta * 100 / min(sum, 510-sum)
	switch hi {
	case r:
		h = g - b
		if h < 0 {
			h += 6 * delta
		}
	case g:
		h = 2*delta + b - r
	case b:
		h = 4*delta + r - g
	}
	return h * 60 / delta, s, l
}

func (b hslRange) hue(h int) bool {
	if b.HMin > b.HMax {
		return h >= b.HMin || h < b.HMax
	}
	return h >= b.HMin && h < b.HMax
}

func (b hslRange) overlaps(other hslRange) bool {
	return b.SMin < other.SMax && other.SMin < b.SMax && b.LMin < other.LMax && other.LMin < b.LMax &&
		(b.hue(other.HMin) || other.hue(b.HMin))
}

func (b hslRange) contains(h, s, l int) bool {
	return b.hue(h) && s >= b.SMin && (s < b.SMax || b.SMax == 100) && l >= b.LMin && (l < b.LMax || b.LMax == 100)
}

func (p *hslPalette) match(rgb tracePixel) int {
	h, s, l := rgb.hsl()
	for i, b := range p.ranges {
		if b.contains(h, s, l) {
			return i + 1
		}
	}
	return 0
}

func (m *inkMapping) levelCount(hex string) int {
	return max(1, m.profiles[hex].Depths.Count)
}

func (b hslRange) validate() error {
	if b.HMin < 0 || b.HMin >= 360 || b.HMax < 0 || b.HMax > 360 || b.HMin == b.HMax {
		return errors.New("色相起点须为 0–359°，终点为 0–360°，两端不能相同")
	}
	if b.SMin < 0 || b.SMax > 100 || b.SMin >= b.SMax || b.LMin < 0 || b.LMax > 100 || b.LMin >= b.LMax {
		return errors.New("饱和度和亮度须在 0–100% 之间，起点小于终点")
	}
	return nil
}

func (m *inkMapping) conflicts(hex, other string) bool {
	return hex == other || m.enabled(hex) && m.enabled(other)
}

func (m *inkMapping) collision(index int, b hslRange, hex string) int {
	for i, existing := range m.rules {
		if i != index && m.conflicts(hex, existing.hex) && b.overlaps(existing.bounds) {
			return i
		}
	}
	return -1
}

func (m *inkMapping) checkRule(index int, rule hatchRule) error {
	b := rule.bounds
	if err := b.validate(); err != nil {
		return err
	}
	pen := m.index(rule.hex)
	if pen < 0 {
		return errors.New("请选择范围画笔")
	}
	if rule.levels == 0 || rule.levels>>m.levelCount(rule.hex) != 0 {
		return errors.New("请至少选择一个有效的笔压挡位")
	}
	if i := m.collision(index, b, rule.hex); i >= 0 {
		if index < 0 {
			index = len(m.rules)
		}
		other := m.pen(m.index(m.rules[i].hex))
		return fmt.Errorf("范围 %d（%s）与第 %d 个 HSL 范围重叠（%s）", index+1, m.pen(pen).label(), i+1, other.label())
	}
	return nil
}

// Validate each pair once, using the same overlap policy as the editor.
func (m *inkMapping) validateRules() error {
	prefix := *m
	for i, rule := range m.rules {
		prefix.rules = m.rules[:i]
		if err := prefix.checkRule(i, rule); err != nil {
			return err
		}
	}
	return nil
}

// Traces index only enabled rules. Labels refer to the full library.
func (m *inkMapping) ruleNumber(n int) int {
	for i, rule := range m.rules {
		if m.enabled(rule.hex) {
			n--
			if n == 0 {
				return i + 1
			}
		}
	}
	return 0
}

func (m *inkMapping) setRule(index int, rule hatchRule) error {
	if err := m.checkRule(index, rule); err != nil {
		return err
	}
	if index == -1 {
		m.rules = append(slices.Clip(m.rules), rule)
	} else {
		sameBounds := m.rules[index].bounds == rule.bounds
		m.rules = slices.Clone(m.rules)
		m.rules[index] = rule
		if sameBounds {
			return nil
		}
	}
	m.rebuildPalette()
	return nil
}

func (m *inkMapping) removeRule(index int) {
	m.rules = slices.Delete(slices.Clone(m.rules), index, index+1)
	m.rebuildPalette()
}

func (m *inkMapping) rebuildPalette() {
	m.palette = &hslPalette{ranges: make([]hslRange, len(m.rules))}
	for i, rule := range m.rules {
		m.palette.ranges[i] = rule.bounds
	}
}

// Map dark-to-light trace bands onto the selected physical levels only.
// Encode back onto the shared scale so preview widths and measured batches
// decode exactly the same level, including for pens with fewer levels.
func (r hatchRule) pressureMap(count, bands int) [4]int {
	var levels [4]int
	n := bits.OnesCount8(r.levels)
	for i, mask := 0, r.levels; mask != 0; i++ {
		bit := bits.Len8(mask) - 1
		levels[i] = penLevel(count-1-bit, count, bands)
		mask &^= 1 << bit
	}
	var result [4]int
	for band := range bands {
		result[band] = levels[penLevel(band, bands, n)]
	}
	return result
}
