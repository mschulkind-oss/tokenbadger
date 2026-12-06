package spend

import (
	"context"
	"slices"
	"sort"
)

// Path is the owned logical key. ReadPath, when set, is a freshly discovered
// physical producer path; saved aliases alone never grant IO authority.
func sourceReadPath(s source) string {
	if s.ReadPath != "" {
		return s.ReadPath
	}
	return s.Path
}

func retainSourceIdentities(ctx context.Context, tx sqlRunner, d *discovery, prior map[string]source) error {
	metadata := map[string]source{}
	rows, err := tx.QueryContext(ctx, "SELECT state FROM claude_metadata_sources")
	if err != nil {
		return err
	}
	for rows.Next() {
		var raw string
		var s source
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		if err = decode(raw, &s); err != nil {
			rows.Close()
			return err
		}
		metadata[s.Path] = s
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	remapSourceIdentities(d.Sources, prior)
	remapSourceIdentities(d.MetadataSources, metadata)
	return nil
}

func remapSourceIdentities(current []source, prior map[string]source) {
	paths := make([]string, 0, len(prior))
	for p := range prior {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	used := map[string]bool{}
	// Reserve actual current logical paths before assigning aliases, independent
	// of enumeration order (a re-added path may now contain a different inode).
	for _, s := range current {
		if _, ok := prior[s.Path]; ok {
			used[s.Path] = true
		}
	}
	for i := range current {
		s := &current[i]
		if _, ok := prior[s.Path]; ok {
			continue
		}
		for _, p := range paths {
			o := prior[p]
			if used[p] || o.Agent != s.Agent {
				continue
			}
			sameInode := o.Meta.Dev == s.Meta.Dev && o.Meta.Inode == s.Meta.Inode
			if !sameInode && sourceReadPath(o) != s.Path && !slices.Contains(o.Aliases, s.Path) {
				continue
			}
			s.ReadPath = s.Path
			s.Path = p
			used[p] = true
			break
		}
	}
}
