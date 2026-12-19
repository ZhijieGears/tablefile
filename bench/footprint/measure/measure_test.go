package measure

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const self = "github.com/ZhijieGears/tablefile/bench/footprint/measure"

func TestEveryFootprintProgramStartsFromMeasure(t *testing.T) {
	programs, err := filepath.Glob(filepath.Join("..", "*", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(programs, func(p string) bool { return filepath.Base(filepath.Dir(p)) == "baseline" }) {
		t.Fatal("no footprint/baseline program")
	}
	for _, p := range programs {
		src, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		var imports []string
		for _, i := range f.Imports {
			path, _ := strconv.Unquote(i.Path.Value)
			imports = append(imports, path)
		}
		fromMeasure := slices.ContainsFunc(imports, func(i string) bool { return i == self || strings.HasPrefix(i, self+"/") })
		if !fromMeasure || slices.Contains(imports, "github.com/ZhijieGears/devkit/go/bench") {
			t.Errorf("%s imports %v: a footprint program calls measure.Run (or a package under measure, such as cheap.RunC for a candidate allocating through C), which brings the base every program shares (the Gear's gen, the cases), and not bench.Footprint itself", p, imports)
		}
	}
}
