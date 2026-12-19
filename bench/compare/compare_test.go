package compare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ZhijieGears/devkit/go/bench"
)

var root = filepath.Join("..", "..")

func TestCorrectness(t *testing.T) {
	for _, p := range Parts {
		cases, echo, err := p.Cases(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range p.Candidates {
			passed := 0
			for _, k := range cases {
				if p.Passes(c, c.Input(k), k, echo) {
					passed++
				}
			}
			t.Logf("CASES\t%s\t%s\t%d/%d", p.Name, c.Name, passed, len(cases))
		}
	}
}

func BenchmarkParts(b *testing.B) {
	var names []string
	for _, n := range strings.Split(os.Getenv("PARTS"), "\n") {
		if n != "" {
			names = append(names, n)
		}
	}
	parts, err := Find(names)
	if err != nil {
		b.Fatal(err)
	}
	for _, p := range parts {
		cases, _, err := p.Cases(root)
		if err != nil {
			b.Fatal(err)
		}
		cands := p.BenchCandidates(cases)
		b.Run(p.Name, func(b *testing.B) { bench.Part(b, cands) })
	}
}
