package diff

import (
	"reflect"
	"slices"
)

type Snapshot struct {
	Project   string   `json:"project_id"`
	Windows   []Window `json:"windows"`
	Truncated bool     `json:"truncated"`
}

type Window struct {
	Key    string  `json:"key"`
	Kind   string  `json:"kind"`
	Name   string  `json:"long_name"`
	Layers []Layer `json:"layers"`
}

type Layer struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Rows    int    `json:"rows"`
	Cols    int    `json:"cols"`
	Plots   []Item `json:"plots"`
	Objects []Item `json:"objects"`
}

type Item struct {
	Key   string `json:"key"`
	Name  string `json:"name,omitempty"`
	Style string `json:"style,omitempty"`
}

type LayerChange struct {
	Key     string   `json:"key"`
	Before  *Layer   `json:"before,omitempty"`
	After   *Layer   `json:"after,omitempty"`
	Added   []string `json:"added_objects,omitempty"`
	Removed []string `json:"removed_objects,omitempty"`
	Changed []string `json:"changed_objects,omitempty"`
}

type WindowChange struct {
	Key    string        `json:"key"`
	Change string        `json:"change"`
	Layers []LayerChange `json:"layers,omitempty"`
}

type ChangeSet struct {
	Coverage string         `json:"coverage"`
	Windows  []WindowChange `json:"windows,omitempty"`
}

type Summary struct {
	Coverage string   `json:"coverage"`
	Added    int      `json:"added"`
	Changed  int      `json:"changed"`
	Removed  int      `json:"removed"`
	Windows  []string `json:"windows,omitempty"`
}

func Between(before, after Snapshot) ChangeSet {
	result := ChangeSet{Coverage: "complete"}
	if before.Project == "" || before.Project != after.Project {
		result.Coverage = "unavailable"
		return result
	}
	if before.Truncated || after.Truncated {
		result.Coverage = "partial"
	}
	oldWindows, newWindows := index(before.Windows, windowKey), index(after.Windows, windowKey)
	for _, key := range keys(oldWindows, newWindows) {
		old, had := oldWindows[key]
		newWindow, has := newWindows[key]
		switch {
		case !had && !before.Truncated:
			result.Windows = append(result.Windows, WindowChange{key, "added", changes(nil, newWindow.Layers, false, after.Truncated)})
		case !has && !after.Truncated:
			result.Windows = append(result.Windows, WindowChange{key, "removed", changes(old.Layers, nil, before.Truncated, false)})
		case had && has && !reflect.DeepEqual(old, newWindow):
			layers := changes(old.Layers, newWindow.Layers, before.Truncated, after.Truncated)
			if len(layers) != 0 || old.Name != newWindow.Name || old.Kind != newWindow.Kind {
				result.Windows = append(result.Windows, WindowChange{key, "changed", layers})
			}
		}
	}
	return result
}

func (d ChangeSet) Summary() Summary {
	result := Summary{Coverage: d.Coverage}
	for _, window := range d.Windows {
		var sign string
		switch window.Change {
		case "added":
			result.Added++
			sign = "+"
		case "removed":
			result.Removed++
			sign = "-"
		case "changed":
			result.Changed++
			sign = "~"
		}
		if len(result.Windows) < 4 {
			result.Windows = append(result.Windows, sign+window.Key)
		}
	}
	return result
}

func changes(before, after []Layer, oldTruncated, newTruncated bool) []LayerChange {
	old, newer := index(before, layerKey), index(after, layerKey)
	var results []LayerChange
	for _, key := range keys(old, newer) {
		a, had := old[key]
		b, has := newer[key]
		item := LayerChange{Key: key}
		switch {
		case !had && !oldTruncated:
			item.After = &b
		case !has && !newTruncated:
			item.Before = &a
		case had && has && !reflect.DeepEqual(a, b):
			oldItems := index(append(slices.Clone(a.Plots), a.Objects...), itemKey)
			newItems := index(append(slices.Clone(b.Plots), b.Objects...), itemKey)
			for _, id := range keys(oldItems, newItems) {
				from, oldFound := oldItems[id]
				to, newFound := newItems[id]
				switch {
				case !oldFound && !oldTruncated:
					item.Added = append(item.Added, id)
				case !newFound && !newTruncated:
					item.Removed = append(item.Removed, id)
				case oldFound && newFound && from != to:
					item.Changed = append(item.Changed, id)
				}
			}
			if a.Rows == b.Rows && a.Cols == b.Cols && a.Name == b.Name &&
				len(item.Added)+len(item.Changed)+len(item.Removed) == 0 {
				continue
			}
			item.Before, item.After = &a, &b
		default:
			continue
		}
		results = append(results, item)
	}
	return results
}

func index[T any](list []T, key func(T) string) map[string]T {
	items := make(map[string]T, len(list))
	for _, item := range list {
		items[key(item)] = item
	}
	return items
}

func keys[T any](a, b map[string]T) []string {
	items := make([]string, 0, len(a)+len(b))
	for key := range a {
		items = append(items, key)
	}
	for key := range b {
		if _, exists := a[key]; !exists {
			items = append(items, key)
		}
	}
	slices.Sort(items)
	return items
}

func windowKey(item Window) string { return item.Key }
func layerKey(item Layer) string   { return item.Key }
func itemKey(item Item) string     { return item.Key }
