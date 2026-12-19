package main

import (
	"fmt"
	"os"

	"github.com/ZhijieGears/tablefile/bench/compare"
)

func main() {
	parts, err := compare.Find(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for _, p := range parts {
		for i, c := range p.Candidates {
			fmt.Printf("%s\t%d\t%s\t%s\n", p.Name, i, c.Name, c.Footprint)
		}
	}
}
