package dataset

import (
	"fmt"
	"strings"

	"openward/src/wardbell"
)

// Split names. Whole families are assigned to one split, never single rows.
const (
	SplitTrain = "train"
	SplitVal   = "val"
	SplitTest  = "test"
)

// SplitNames returns the split names in output order.
func SplitNames() []string {
	return []string{SplitTrain, SplitVal, SplitTest}
}

// Split assigns each scenario family to exactly one of train, val and test.
type Split struct {
	Train []string
	Val   []string
	Test  []string
}

// DefaultSplit holds out the stolen-key and blip families as the test set and
// the port-scan and planned-maintenance families as the validation set.
func DefaultSplit() Split {
	return Split{
		Train: []string{"server_pings_user", "tunnel_or_service_down", "large_legitimate_download", "laptop_sleep"},
		Val:   []string{"port_scan_guest_or_employee", "planned_maintenance"},
		Test:  []string{"stolen_key_new_endpoint", "self_healing_blip"},
	}
}

// ParseFamilyList parses a comma-separated family list. Empty items and
// surrounding spaces are rejected or trimmed; an empty string is an empty list.
func ParseFamilyList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	list := make([]string, 0, len(parts))
	for _, part := range parts {
		name := strings.TrimSpace(part)
		if name == "" {
			return nil, fmt.Errorf("dataset: empty family name in %q", raw)
		}
		list = append(list, name)
	}
	return list, nil
}

func (s Split) sets() []struct {
	name     string
	families []string
} {
	return []struct {
		name     string
		families []string
	}{
		{SplitTrain, s.Train},
		{SplitVal, s.Val},
		{SplitTest, s.Test},
	}
}

// Of returns the split a family belongs to.
func (s Split) Of(family string) (string, bool) {
	for _, set := range s.sets() {
		for _, name := range set.families {
			if name == family {
				return set.name, true
			}
		}
	}
	return "", false
}

// Families returns the families of one split in scenario order.
func (s Split) Families(split string) []string {
	var out []string
	for _, name := range FamilyNames() {
		if got, ok := s.Of(name); ok && got == split {
			out = append(out, name)
		}
	}
	return out
}

// Validate rejects a split that names an unknown family, repeats a family
// inside or across sets, leaves a family unassigned, or has a set without both
// a real and a benign family.
func (s Split) Validate() error {
	seen := make(map[string]string, len(families))
	for _, set := range s.sets() {
		hasReal, hasBenign := false, false
		for _, name := range set.families {
			spec, ok := lookupFamily(name)
			if !ok {
				return fmt.Errorf("dataset: unknown family %q in %s", name, set.name)
			}
			if previous, dup := seen[name]; dup {
				if previous == set.name {
					return fmt.Errorf("dataset: family %q is listed twice in %s", name, set.name)
				}
				return fmt.Errorf("dataset: family %q is in both %s and %s", name, previous, set.name)
			}
			seen[name] = set.name
			if spec.label == wardbell.LabelReal {
				hasReal = true
			} else {
				hasBenign = true
			}
		}
		if !hasReal {
			return fmt.Errorf("dataset: split %s has no real family", set.name)
		}
		if !hasBenign {
			return fmt.Errorf("dataset: split %s has no benign family", set.name)
		}
	}
	for _, spec := range families {
		if _, ok := seen[spec.name]; !ok {
			return fmt.Errorf("dataset: family %q is not assigned to any split", spec.name)
		}
	}
	return nil
}
