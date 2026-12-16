package config

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestDocsListConfigKeys fails when docs/configuration.html does not name a
// key of Config by its full dotted path (for example session.redis.addr).
// When you add a config field, document it there.
func TestDocsListConfigKeys(t *testing.T) {
	b, err := os.ReadFile("../../docs/configuration.html")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	var missing []string
	for _, key := range configKeys(reflect.TypeOf(Config{}), "") {
		if !strings.Contains(doc, key) {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		t.Errorf("docs/configuration.html does not document %v", missing)
	}
}

// configKeys lists the dotted yaml paths of t's leaf fields.
func configKeys(t reflect.Type, prefix string) []string {
	var keys []string
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			continue
		}
		key := prefix + name
		ft := f.Type
		if ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct && ft != reflect.TypeOf(time.Duration(0)) {
			keys = append(keys, configKeys(ft, key+".")...)
			continue
		}
		keys = append(keys, key)
	}
	return keys
}
