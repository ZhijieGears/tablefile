package ops

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/twmb/avro"
)

// Every must-reject vector of Avro (tests/data/hostile/avro/binary-rejections.json, AVRO-4304 of Apache Avro 1.12) is an error of the decoder, not
// a value, a crash or a run out of memory.
func TestAvroBinaryRejections(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "tests", "data", "hostile", "avro", "binary-rejections.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Vectors []struct {
			Name, Schema, BytesHex string
		} `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Vectors) == 0 {
		t.Fatal("no vectors")
	}
	for _, v := range doc.Vectors {
		b, err := hex.DecodeString(v.BytesHex)
		if err != nil {
			t.Fatal(err)
		}
		s, err := avro.Parse(v.Schema)
		if err != nil {
			continue // a schema twmb/avro v1.11.0 refuses is rejected before any byte is read
		}
		n, err := avroField(s.Root(), "value", 0, DefaultLimits())
		if err != nil {
			continue
		}
		r := &avroReader{b: b, limit: len(b)}
		if _, err := n.decode(r); err == nil {
			t.Errorf("%s: decoded without an error", v.Name)
		}
	}
}
