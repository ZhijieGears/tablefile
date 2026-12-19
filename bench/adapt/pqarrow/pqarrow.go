// Package pqarrow reads Parquet with apache/arrow-go v18.9.0's pqarrow, Apache Arrow's Go implementation, into the
// contract's cells through this Gear's Arrow converter (the one Arrow IPC reading uses).
package pqarrow

import (
	"bytes"
	"context"
	"encoding/base64"

	"github.com/apache/arrow-go/v18/arrow/memory"
	"github.com/apache/arrow-go/v18/parquet/file"
	"github.com/apache/arrow-go/v18/parquet/pqarrow"

	"github.com/ZhijieGears/tablefile/gen"
	"github.com/ZhijieGears/tablefile/ops"
)

func Prepare(c map[string]any) any {
	s, _ := c["file"].(string)
	b, _ := base64.StdEncoding.DecodeString(s)
	return b
}

func Read(in any) any {
	b, _ := in.([]byte)
	rd, err := file.NewParquetReader(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	fr, err := pqarrow.NewFileReader(rd, pqarrow.ArrowReadProperties{}, memory.DefaultAllocator)
	if err != nil {
		return nil
	}
	tbl, err := fr.ReadTable(context.Background())
	if err != nil {
		return nil
	}
	defer tbl.Release()
	ipcFile, err := ops.ArrowTableFile(tbl)
	if err != nil {
		return nil
	}
	r, err := ops.ReadTable(context.Background(), gen.File(base64.StdEncoding.EncodeToString(ipcFile)), &gen.ReadTableRequest{}, ops.DefaultLimits())
	if err != nil || !r.Valid {
		return nil
	}
	return r.Table.Value
}
