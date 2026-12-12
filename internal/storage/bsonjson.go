package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// The MongoDB backend stores a record's JSON as a BSON sub-document, so the
// data stays readable in the mongo shell. The conversion is exact: jsonToBSON
// only succeeds when bsonToJSON gives back the same bytes. Anything that
// cannot make the trip unchanged (a number written as 1.0, a key starting
// with "$" or holding a ".", a key used twice, a top-level value that is not an object, string
// escapes that encoding/json would write differently) is stored as JSON text
// instead. Both forms are read back the same way.

// errNotExact means a JSON value has no BSON form that converts back to the
// same bytes.
var errNotExact = errors.New("storage: JSON has no exact BSON form")

// jsonToBSON converts a JSON object to a BSON document whose bsonToJSON form
// is byte-identical to data. It returns errNotExact when there is none.
func jsonToBSON(data []byte) (bson.D, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if tok != json.Delim('{') {
		return nil, errNotExact
	}
	doc, err := readObject(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errNotExact
	}
	raw, err := bson.Marshal(doc)
	if err != nil {
		return nil, errNotExact
	}
	back, err := bsonToJSON(raw)
	if err != nil || !bytes.Equal(back, data) {
		return nil, errNotExact
	}
	return doc, nil
}

func readObject(dec *json.Decoder) (bson.D, error) {
	doc := bson.D{}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		if !safeKey(key) || seen[key] {
			return nil, errNotExact
		}
		seen[key] = true
		v, err := readValue(dec)
		if err != nil {
			return nil, err
		}
		doc = append(doc, bson.E{Key: key, Value: v})
	}
	_, err := dec.Token() // '}'
	return doc, err
}

func readArray(dec *json.Decoder) (bson.A, error) {
	arr := bson.A{}
	for dec.More() {
		v, err := readValue(dec)
		if err != nil {
			return nil, err
		}
		arr = append(arr, v)
	}
	_, err := dec.Token() // ']'
	return arr, err
}

func readValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		if v == '{' {
			return readObject(dec)
		}
		return readArray(dec)
	case json.Number:
		return exactNumber(v.String())
	default: // string, bool, nil
		return v, nil
	}
}

// exactNumber returns an int64 or float64 that formats back to s.
func exactNumber(s string) (any, error) {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil && strconv.FormatInt(i, 10) == s {
		return i, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, errNotExact
	}
	if b, err := json.Marshal(f); err != nil || string(b) != s {
		return nil, errNotExact
	}
	return f, nil
}

// safeKey reports whether MongoDB stores key as an ordinary field name on
// every supported server version.
func safeKey(key string) bool {
	return key != "" && !strings.HasPrefix(key, "$") && !strings.ContainsAny(key, ".\x00")
}

// bsonToJSON converts a BSON document to compact JSON, writing strings and
// numbers the way encoding/json does.
func bsonToJSON(doc bson.Raw) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeDoc(&buf, doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeDoc(buf *bytes.Buffer, doc bson.Raw) error {
	elems, err := doc.Elements()
	if err != nil {
		return err
	}
	buf.WriteByte('{')
	for i, e := range elems {
		if i > 0 {
			buf.WriteByte(',')
		}
		key, err := json.Marshal(e.Key())
		if err != nil {
			return err
		}
		buf.Write(key)
		buf.WriteByte(':')
		if err := writeValue(buf, e.Value()); err != nil {
			return fmt.Errorf("%s: %w", e.Key(), err)
		}
	}
	buf.WriteByte('}')
	return nil
}

func writeValue(buf *bytes.Buffer, v bson.RawValue) error {
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		return writeDoc(buf, v.Document())
	case bson.TypeArray:
		vals, err := v.Array().Values()
		if err != nil {
			return err
		}
		buf.WriteByte('[')
		for i, item := range vals {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeValue(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case bson.TypeString:
		b, err := json.Marshal(v.StringValue())
		if err != nil {
			return err
		}
		buf.Write(b)
	case bson.TypeInt32:
		buf.WriteString(strconv.FormatInt(int64(v.Int32()), 10))
	case bson.TypeInt64:
		buf.WriteString(strconv.FormatInt(v.Int64(), 10))
	case bson.TypeDouble:
		b, err := json.Marshal(v.Double())
		if err != nil {
			return err
		}
		buf.Write(b)
	case bson.TypeBoolean:
		buf.WriteString(strconv.FormatBool(v.Boolean()))
	case bson.TypeNull:
		buf.WriteString("null")
	default:
		return fmt.Errorf("unsupported BSON type %s", v.Type)
	}
	return nil
}

// encodeData returns the value stored in a document's data field: a BSON
// document when the JSON converts exactly, otherwise the JSON text.
func encodeData(data []byte) any {
	if doc, err := jsonToBSON(data); err == nil {
		return doc
	}
	return string(data)
}

// decodeData reverses encodeData.
func decodeData(v bson.RawValue) ([]byte, error) {
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		return bsonToJSON(v.Document())
	case bson.TypeString:
		s := v.StringValue()
		if !json.Valid([]byte(s)) {
			return nil, errors.New("data is not valid JSON")
		}
		return []byte(s), nil
	default:
		return nil, fmt.Errorf("data has BSON type %s; want a document or a string", v.Type)
	}
}
