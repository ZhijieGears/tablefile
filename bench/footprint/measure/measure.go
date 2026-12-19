package measure

import (
	"fmt"
	"os"

	"github.com/ZhijieGears/devkit/go/bench"

	"github.com/ZhijieGears/tablefile/bench/cases"
	_ "github.com/ZhijieGears/tablefile/gen"
)

func Run(part string, prepare func(c map[string]any) any, run func(in any) any) {
	bench.Footprint(Inputs(part, prepare), Runner(run))
}

func Inputs(part string, prepare func(c map[string]any) any) func() []any {
	return func() []any {
		if part == "" {
			return nil
		}
		src, err := cases.Of(part)
		if err == nil {
			var cs []map[string]any
			if cs, _, err = src.Read(part, ".."); err == nil {
				ins := make([]any, len(cs))
				for i, c := range cs {
					ins[i] = any(c)
					if prepare != nil {
						ins[i] = prepare(c)
					}
				}
				return ins
			}
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
		return nil
	}
}

func Runner(run func(in any) any) func(any) {
	return func(in any) {
		if run != nil {
			run(in)
		}
	}
}
