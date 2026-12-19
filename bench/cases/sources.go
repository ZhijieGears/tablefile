package cases

import (
	"fmt"
	"strings"
)

// largeRows is the size of the generated table of the timed Avro part: big enough that the per-row work, not the
// per-request overhead, decides the readings (launchpad gears/README.md section 2.3).
const largeRows = 100000

func init() {
	Sources["字符集探测"] = Source{File: "detect-csv.json"}
	Sources["CSV 方言探测"] = Source{File: "detect-csv.json"}
	Sources["CSV 流式读"] = Source{File: "read-csv.json"}
	Sources["CSV 流式写"] = Source{File: "write-csv.json"}
	Sources["Parquet 读"] = Source{File: "read-table.json", Select: format("parquet")}
	Sources["Parquet 写"] = Source{File: "write-table.json", Select: writes("parquet")}
	Sources["Arrow IPC 读写"] = Source{File: "read-table.json", Select: format("arrow", "arrow_stream")}
	Sources["Avro 读写"] = Source{File: "write-table.json", Select: writes("avro"), Generate: largeAvro}
}

type m = map[string]any

func format(fs ...string) func(map[string]any) bool {
	return func(c map[string]any) bool {
		for _, f := range fs {
			if c["format"] == f {
				return true
			}
		}
		return false
	}
}

func writes(f string) func(map[string]any) bool {
	return func(c map[string]any) bool {
		r, _ := c["request"].(map[string]any)
		return r["format"] == f && c["valid"] == true
	}
}

func largeAvro() []map[string]any {
	schema := []any{
		m{"name": "id", "type": "int64", "nullable": false},
		m{"name": "name", "type": "string", "nullable": true},
		m{"name": "amount", "type": "decimal", "nullable": true, "precision": 18, "scale": 2},
		m{"name": "at", "type": "timestamp", "nullable": true, "unit": "us", "timezone": "UTC"},
		m{"name": "score", "type": "float64", "nullable": false},
		m{"name": "tags", "type": "list", "nullable": true, "item": m{"name": "item", "type": "string", "nullable": false}},
	}
	rows := make([]any, largeRows)
	for i := range rows {
		var name any = fmt.Sprintf("customer %d", i)
		if i%7 == 0 {
			name = nil
		}
		rows[i] = []any{
			fmt.Sprint(i), name, fmt.Sprintf("%d.%02d", i*37%100000, i%100),
			fmt.Sprintf("2024-%02d-%02dT%02d:%02d:%02d.%06dZ", i%12+1, i%28+1, i%24, i%60, i*7%60, i%1000000),
			fmt.Sprintf("%d.25", i%1000), "[" + strings.TrimSuffix(strings.Repeat(`"t",`, i%4), ",") + "]",
		}
	}
	return []map[string]any{{
		"note": fmt.Sprintf("a generated table of %d rows", largeRows), "request": m{
			"format": "avro", "codec": "snappy",
			"schema": schema, "table": m{"columns": []any{"id", "name", "amount", "at", "score", "tags"}, "rows": rows}, "row_group_rows": 4096,
		},
		"valid": true, "problems": []any{},
	}}
}
