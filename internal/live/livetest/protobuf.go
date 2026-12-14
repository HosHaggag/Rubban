package livetest

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
)

// protobufMagic starts every Kubernetes protobuf body: "k8s\0", then a runtime.Unknown.
var protobufMagic = []byte("k8s\x00")

// decodeProtobuf reads a Secret or ConfigMap sent in Kubernetes protobuf, as client-go's typed
// clients write them (Helm's release storage does). Other kinds and fields are not needed.
func decodeProtobuf(body []byte) (Object, error) {
	if !bytes.HasPrefix(body, protobufMagic) {
		return nil, errors.New("protobuf body without the k8s envelope")
	}
	unknown, err := pbFields(body[len(protobufMagic):])
	if err != nil {
		return nil, err
	}
	var kind, apiVersion string
	var raw []byte
	for _, f := range unknown {
		switch f.num {
		case 1: // typeMeta
			tm, err := pbFields(f.bytes)
			if err != nil {
				return nil, err
			}
			for _, t := range tm {
				if t.num == 1 {
					apiVersion = string(t.bytes)
				} else if t.num == 2 {
					kind = string(t.bytes)
				}
			}
		case 2:
			raw = f.bytes
		}
	}
	if kind != "Secret" && kind != "ConfigMap" {
		return nil, fmt.Errorf("protobuf %q is not supported by the fake (only Secret and ConfigMap)", kind)
	}
	fields, err := pbFields(raw)
	if err != nil {
		return nil, err
	}
	obj := Object{"apiVersion": apiVersion, "kind": kind}
	data, binary := Object{}, Object{}
	for _, f := range fields {
		switch {
		case f.num == 1:
			meta, err := pbObjectMeta(f.bytes)
			if err != nil {
				return nil, err
			}
			obj["metadata"] = meta
		case f.num == 2 && kind == "Secret", f.num == 3 && kind == "ConfigMap":
			k, v, err := pbMapEntry(f.bytes)
			if err != nil {
				return nil, err
			}
			binary[k] = base64.StdEncoding.EncodeToString(v)
		case f.num == 2 && kind == "ConfigMap", f.num == 4 && kind == "Secret":
			k, v, err := pbMapEntry(f.bytes)
			if err != nil {
				return nil, err
			}
			if kind == "Secret" { // stringData: stored as data, like the API server
				binary[k] = base64.StdEncoding.EncodeToString(v)
			} else {
				data[k] = string(v)
			}
		case f.num == 3 && kind == "Secret":
			obj["type"] = string(f.bytes)
		}
	}
	if kind == "Secret" {
		obj["data"] = binary
	} else {
		obj["data"] = data
		if len(binary) > 0 {
			obj["binaryData"] = binary
		}
	}
	if obj["metadata"] == nil {
		obj["metadata"] = Object{}
	}
	return obj, nil
}

func pbObjectMeta(b []byte) (Object, error) {
	fields, err := pbFields(b)
	if err != nil {
		return nil, err
	}
	meta := Object{}
	labels, annotations := Object{}, Object{}
	finalizers := []any{}
	for _, f := range fields {
		switch f.num {
		case 1:
			meta["name"] = string(f.bytes)
		case 2:
			meta["generateName"] = string(f.bytes)
		case 3:
			meta["namespace"] = string(f.bytes)
		case 5:
			meta["uid"] = string(f.bytes)
		case 6:
			meta["resourceVersion"] = string(f.bytes)
		case 11, 12:
			k, v, err := pbMapEntry(f.bytes)
			if err != nil {
				return nil, err
			}
			if f.num == 11 {
				labels[k] = string(v)
			} else {
				annotations[k] = string(v)
			}
		case 14:
			finalizers = append(finalizers, string(f.bytes))
		}
	}
	if len(labels) > 0 {
		meta["labels"] = labels
	}
	if len(annotations) > 0 {
		meta["annotations"] = annotations
	}
	if len(finalizers) > 0 {
		meta["finalizers"] = finalizers
	}
	return meta, nil
}

func pbMapEntry(b []byte) (string, []byte, error) {
	fields, err := pbFields(b)
	if err != nil {
		return "", nil, err
	}
	var k string
	var v []byte
	for _, f := range fields {
		if f.num == 1 {
			k = string(f.bytes)
		} else if f.num == 2 {
			v = f.bytes
		}
	}
	return k, v, nil
}

type pbField struct {
	num   int
	bytes []byte // length-delimited fields
}

// pbFields splits a protobuf message into its fields; varint and fixed fields are skipped.
func pbFields(b []byte) ([]pbField, error) {
	var out []pbField
	for len(b) > 0 {
		key, n := pbVarint(b)
		if n <= 0 {
			return nil, errors.New("bad protobuf key")
		}
		b = b[n:]
		num, wire := int(key>>3), key&7
		switch wire {
		case 0:
			_, n = pbVarint(b)
			if n <= 0 {
				return nil, errors.New("bad protobuf varint")
			}
			b = b[n:]
		case 1:
			if len(b) < 8 {
				return nil, errors.New("short protobuf fixed64")
			}
			b = b[8:]
		case 2:
			l, n := pbVarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return nil, errors.New("bad protobuf length")
			}
			out = append(out, pbField{num, b[n : n+int(l)]})
			b = b[n+int(l):]
		case 5:
			if len(b) < 4 {
				return nil, errors.New("short protobuf fixed32")
			}
			b = b[4:]
		default:
			return nil, fmt.Errorf("protobuf wire type %d is not supported", wire)
		}
	}
	return out, nil
}

func pbVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}
