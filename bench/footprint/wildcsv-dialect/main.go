package main

import (
	"github.com/ZhijieGears/tablefile/bench/adapt/own"
	"github.com/ZhijieGears/tablefile/bench/adapt/wildcsv"
	"github.com/ZhijieGears/tablefile/bench/footprint/measure"
)

func main() { measure.Run("CSV 方言探测", own.Text, wildcsv.DetectDialect) }
