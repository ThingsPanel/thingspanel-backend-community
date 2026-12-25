package endpoint

import (
	"encoding"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"github.com/go-playground/validator/v10"
)

var bindingRules = func() *validator.Validate { v := validator.New(); v.SetTagName("binding"); return v }()

func validate(v reflect.Value) error {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		return validate(v.Elem())
	}
	switch v.Kind() {
	case reflect.Struct:
		return bindingRules.Struct(v.Interface())
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := validate(v.Index(i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Call) DecodeJSON(dst any) error {
	if err := json.NewDecoder(c.Request.Body).Decode(dst); err != nil {
		return err
	}
	return validate(reflect.ValueOf(dst))
}

func (c *Call) DecodeQuery(dst any) error {
	v := reflect.ValueOf(dst)
	if v.Kind() != reflect.Pointer || v.IsNil() || v.Elem().Kind() != reflect.Struct {
		return fmt.Errorf("expected query struct pointer")
	}
	if err := decodeFields(v.Elem(), c.Request.URL.Query()); err != nil {
		return err
	}
	return validate(v)
}
func decodeFields(v reflect.Value, q url.Values) error {
	for i := 0; i < v.NumField(); i++ {
		field, meta := v.Field(i), v.Type().Field(i)
		if !field.CanSet() {
			continue
		}
		key, opt, _ := strings.Cut(meta.Tag.Get("form"), ",")
		if key == "-" {
			continue
		}
		if key == "" {
			key = meta.Name
		}
		values, ok := q[key]
		if !ok && strings.HasPrefix(opt, "default=") {
			values = []string{strings.TrimPrefix(opt, "default=")}
			ok = true
		}
		if !ok {
			if field.Kind() == reflect.Struct {
				if err := decodeFields(field, q); err != nil {
					return err
				}
			}
			continue
		}
		if err := setField(field, values); err != nil {
			return fmt.Errorf("invalid query parameter %s", key)
		}
	}
	return nil
}
func setField(v reflect.Value, values []string) error {
	if len(values) == 0 {
		return nil
	}
	if v.Kind() == reflect.Pointer {
		v.Set(reflect.New(v.Type().Elem()))
		return setField(v.Elem(), values)
	}
	if t, ok := v.Addr().Interface().(encoding.TextUnmarshaler); ok {
		return t.UnmarshalText([]byte(values[0]))
	}
	raw := values[0]
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
	case reflect.Slice:
		val := reflect.MakeSlice(v.Type(), len(values), len(values))
		for i, s := range values {
			if err := setField(val.Index(i), []string{s}); err != nil {
				return err
			}
		}
		v.Set(val)
	case reflect.Bool:
		if raw == "" {
			raw = "false"
		}
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		v.SetBool(value)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if raw == "" {
			raw = "0"
		}
		value, err := strconv.ParseInt(raw, 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetInt(value)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if raw == "" {
			raw = "0"
		}
		value, err := strconv.ParseUint(raw, 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetUint(value)
	case reflect.Float32, reflect.Float64:
		if raw == "" {
			raw = "0"
		}
		value, err := strconv.ParseFloat(raw, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetFloat(value)
	default:
		return json.Unmarshal([]byte(raw), v.Addr().Interface())
	}
	return nil
}
