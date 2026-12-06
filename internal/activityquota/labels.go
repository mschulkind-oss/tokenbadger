package activityquota

import "strings"

// relabeled returns the windows with owner-set labels applied by exact window id.
// The window id is never changed. With no matching key the input is returned as is.
func relabeled(windows []Window, labels map[string]string) []Window {
	if len(labels) == 0 {
		return windows
	}
	out := append([]Window(nil), windows...)
	for i := range out {
		if l, ok := labels[out[i].ID]; ok {
			if l = strings.TrimSpace(l); l != "" {
				out[i].Label = l
			}
		}
	}
	return out
}
