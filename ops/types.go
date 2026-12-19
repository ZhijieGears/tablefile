package ops

import "github.com/ZhijieGears/tablefile/gen"

// The field types of contract/openapi.yaml (FieldType, an x-extensible-enum, so not generated).
const (
	TypeNull        gen.FieldType = "null"
	TypeBoolean     gen.FieldType = "boolean"
	TypeInt8        gen.FieldType = "int8"
	TypeInt16       gen.FieldType = "int16"
	TypeInt32       gen.FieldType = "int32"
	TypeInt64       gen.FieldType = "int64"
	TypeUint8       gen.FieldType = "uint8"
	TypeUint16      gen.FieldType = "uint16"
	TypeUint32      gen.FieldType = "uint32"
	TypeUint64      gen.FieldType = "uint64"
	TypeFloat16     gen.FieldType = "float16"
	TypeFloat32     gen.FieldType = "float32"
	TypeFloat64     gen.FieldType = "float64"
	TypeDecimal     gen.FieldType = "decimal"
	TypeString      gen.FieldType = "string"
	TypeBinary      gen.FieldType = "binary"
	TypeFixedBinary gen.FieldType = "fixed_binary"
	TypeDate        gen.FieldType = "date"
	TypeTime        gen.FieldType = "time"
	TypeTimestamp   gen.FieldType = "timestamp"
	TypeDuration    gen.FieldType = "duration"
	TypeInterval    gen.FieldType = "interval"
	TypeUUID        gen.FieldType = "uuid"
	TypeEnum        gen.FieldType = "enum"
	TypeList        gen.FieldType = "list"
	TypeStruct      gen.FieldType = "struct"
	TypeMap         gen.FieldType = "map"
	TypeUnion       gen.FieldType = "union"
)

// FieldTypes are every type above, for the test that holds them to the contract.
var FieldTypes = [...]gen.FieldType{
	TypeNull, TypeBoolean, TypeInt8, TypeInt16, TypeInt32, TypeInt64, TypeUint8, TypeUint16, TypeUint32, TypeUint64,
	TypeFloat16, TypeFloat32, TypeFloat64, TypeDecimal, TypeString, TypeBinary, TypeFixedBinary, TypeDate, TypeTime,
	TypeTimestamp, TypeDuration, TypeInterval, TypeUUID, TypeEnum, TypeList, TypeStruct, TypeMap, TypeUnion,
}
