package main

import (
	"os"

	gearkit "github.com/ZhijieGears/gearkit/go"

	"github.com/ZhijieGears/tablefile"
)

var version = "dev"

func main() {
	os.Exit(gearkit.Main(gearkit.Gear{
		Name: "tablefile", Version: version, Manifest: tablefile.Manifest, Open: tablefile.Open,
	}, os.Args[1:], os.Stdout, os.Stderr))
}
