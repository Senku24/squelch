package follow

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/squelch/squelch/services/api/internal/store"
)

// FacilityFile is one data/facilities/<ident>.json file.
type FacilityFile struct {
	Kind     string          `json:"kind"`
	Ident    string          `json:"ident"`
	Geometry json.RawMessage `json:"geometry"`
	Path     string          `json:"-"`
}

// ReadFacilityFiles reads every *.json in dir and checks each geometry parses.
func ReadFacilityFiles(dir string) ([]FacilityFile, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	out := make([]FacilityFile, 0, len(paths))
	for i, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var f FacilityFile
		if err := json.Unmarshal(b, &f); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		f.Path = p
		switch f.Kind {
		case "airport", "tracon", "artcc", "acc":
		default:
			return nil, fmt.Errorf("%s: kind must be airport, tracon, artcc or acc", p)
		}
		if f.Ident == "" || len(f.Geometry) == 0 {
			return nil, fmt.Errorf("%s: ident and geometry are required", p)
		}
		row := store.FacilityRow{ID: fmt.Sprintf("file-%d", i), Kind: f.Kind, Ident: f.Ident, Name: f.Ident, Geometry: f.Geometry}
		if _, errs := BuildIndex([]store.FacilityRow{row}, nil); len(errs) > 0 {
			return nil, fmt.Errorf("%s: %v", p, errs[0])
		}
		out = append(out, f)
	}
	return out, nil
}
