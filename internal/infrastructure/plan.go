package infrastructure

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"getspin/internal/domain"
)

type planJSON struct {
	FormatVersion      string              `json:"format_version"`
	ResourceChanges    []resourceChange    `json:"resource_changes"`
	ResourceDrift      []resourceChange    `json:"resource_drift"`
	RelevantAttributes []relevantAttribute `json:"relevant_attributes"`
}

type resourceChange struct {
	Address string `json:"address"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Change  struct {
		Actions []string       `json:"actions"`
		Before  map[string]any `json:"before"`
		After   map[string]any `json:"after"`
	} `json:"change"`
}

type relevantAttribute struct {
	Resource  string `json:"resource"`
	Attribute []any  `json:"attribute"`
}

func unreadablePlan(format string, args ...any) error {
	return &domain.Error{
		Code:     domain.CodeProvisioningFailed,
		Message:  fmt.Sprintf(format, args...),
		NextStep: "Report this problem with the OpenTofu version in use.",
	}
}

func parsePlan(data []byte) (changes, drift []domain.ResourceChange, err error) {
	var plan planJSON
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, nil, unreadablePlan("getSpin could not read the OpenTofu plan.")
	}
	if major, _, _ := strings.Cut(plan.FormatVersion, "."); major != "1" {
		return nil, nil, unreadablePlan("getSpin cannot read OpenTofu plan format %q.", plan.FormatVersion)
	}
	if changes, err = convert(plan.ResourceChanges); err != nil {
		return nil, nil, err
	}
	if drift, err = convert(relevantDrift(plan)); err != nil {
		return nil, nil, err
	}
	return changes, drift, nil
}

func convert(entries []resourceChange) ([]domain.ResourceChange, error) {
	var out []domain.ResourceChange
	for _, e := range entries {
		if e.Mode == "data" {
			continue
		}
		action, keep, err := changeAction(e)
		if err != nil {
			return nil, err
		}
		if keep {
			out = append(out, domain.ResourceChange{Address: e.Address, Type: e.Type, Action: action})
		}
	}
	slices.SortFunc(out, func(a, b domain.ResourceChange) int { return cmp.Compare(a.Address, b.Address) })
	return out, nil
}

func changeAction(e resourceChange) (domain.ChangeAction, bool, error) {
	switch strings.Join(e.Change.Actions, ",") {
	case "create":
		return domain.ChangeCreate, true, nil
	case "update":
		return domain.ChangeUpdate, true, nil
	case "delete":
		return domain.ChangeDelete, true, nil
	case "delete,create", "create,delete":
		return domain.ChangeReplace, true, nil
	case "no-op", "read":
		return "", false, nil
	}
	return "", false, unreadablePlan("OpenTofu planned an action getSpin does not understand: %v for %s.", e.Change.Actions, e.Address)
}

func relevantDrift(plan planJSON) []resourceChange {
	var kept []resourceChange
	for _, d := range plan.ResourceDrift {
		if d.Change.Before == nil || d.Change.After == nil || slices.ContainsFunc(changedAttributes(d), func(name string) bool {
			return slices.ContainsFunc(plan.RelevantAttributes, func(r relevantAttribute) bool {
				return r.Resource == d.Address && (len(r.Attribute) == 0 || r.Attribute[0] == name)
			})
		}) {
			kept = append(kept, d)
		}
	}
	return kept
}

func changedAttributes(d resourceChange) []string {
	var changed []string
	for name := range d.Change.Before {
		if !reflect.DeepEqual(d.Change.Before[name], d.Change.After[name]) {
			changed = append(changed, name)
		}
	}
	for name := range d.Change.After {
		if _, ok := d.Change.Before[name]; !ok {
			changed = append(changed, name)
		}
	}
	return changed
}
