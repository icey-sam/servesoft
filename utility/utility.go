package utility

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

/*
Validate request data
*/
func Validate(s interface{}) error {
	var errs error

	var m map[string]interface{}
	data, err := json.Marshal(s)
	if err != nil {
		errs = err
	}
	json.Unmarshal(data, &m)

	for k, v := range m {
		if v == nil || v == "" || v == 0 {
			errs = fmt.Errorf("%v, %v is required", errs, k)
		}
	}
	if errs != nil {
		return errs
	}
	return nil
}

/*
Convert struct to map
*/
func ToMap(s interface{}) (map[string]interface{}, reflect.Type, string, error) {
	ty := reflect.TypeOf(s)
	if ty == nil {
		return nil, nil, "", fmt.Errorf("requires struct, got nil")
	}

	val := reflect.ValueOf(s)
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return nil, ty, "", fmt.Errorf("requires non-nil struct pointer")
		}
		val = val.Elem()
		ty = val.Type()
	}

	if ty.Kind() != reflect.Struct {
		return nil, ty, "", fmt.Errorf("requires struct, got %s", ty.Kind())
	}

	name := strings.ToLower(ty.Name())
	m := make(map[string]interface{}, ty.NumField())

	for x := 0; x < ty.NumField(); x++ {
		field := ty.Field(x)

		if field.PkgPath != "" {
			continue
		}

		key := field.Name

		if tag, ok := field.Tag.Lookup("json"); ok {
			tagName := strings.Split(tag, ",")[0]

			if tagName == "-" {
				continue
			}

			if tagName != "" {
				key = tagName
			}
		}

		m[key] = val.Field(x).Interface()
	}

	return m, ty, name, nil
}

/*
ToStruct populates a destination struct pointer from a map of field values.
*/
func ToStruct(m map[string]interface{}, dest interface{}) error {
	rv := reflect.ValueOf(dest)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return fmt.Errorf("destination must be a non-nil pointer to a struct")
	}
	rv = rv.Elem()

	if rv.Kind() != reflect.Struct {
		return fmt.Errorf("requires struct, found %s", rv.Kind())
	}
	ty := rv.Type()

	conv := make(map[string]interface{}, len(m))
	for k, v := range m {
		conv[strings.ToLower(k)] = v
	}

	for x := 0; x < ty.NumField(); x++ {
		field := ty.Field(x)

		// Skip unexported fields.
		if field.PkgPath != "" {
			continue
		}

		key := fieldLookupKey(field)
		if key == "" {
			continue
		}

		value, ok := conv[key]
		if !ok {
			fallback := strings.ToLower(field.Name)
			value, ok = conv[fallback]
		}

		if !ok {
			return fmt.Errorf("field %s unavailable", field.Name)
		}

		if err := assignValue(rv.Field(x), value); err != nil {
			return fmt.Errorf("field %s: %w", field.Name, err)
		}
	}

	return nil
}

/*
ToMapArray converts a pointer to a slice of structs into a slice of maps.
*/
func ToMapArray(i interface{}) ([]map[string]interface{}, reflect.Type, string, error) {
	val := reflect.ValueOf(i)
	if val.Kind() != reflect.Ptr || val.IsNil() {
		return nil, nil, "", fmt.Errorf("requires non-nil pointer to slice, got %T", i)
	}
	val = val.Elem()

	if val.Kind() != reflect.Slice {
		return nil, nil, "", fmt.Errorf("requires pointer to slice, got %T", i)
	}

	ty := val.Type().Elem()
	if ty.Kind() == reflect.Ptr {
		ty = ty.Elem()
	}

	if ty.Kind() != reflect.Struct {
		return nil, ty, "", fmt.Errorf("requires slice of struct, got slice of %s", ty.Kind())
	}

	name := strings.ToLower(ty.Name())
	// Precompute exported field keys.
	type fieldKey struct {
		index int
		key   string
	}

	keys := make([]fieldKey, 0, ty.NumField())
	for f := 0; f < ty.NumField(); f++ {
		field := ty.Field(f)

		if field.PkgPath != "" {
			continue
		}

		key := field.Name

		if tag, ok := field.Tag.Lookup("json"); ok {
			tagName, _, _ := strings.Cut(tag, ",")

			if tagName == "-" {
				continue
			}

			if tagName != "" {
				key = tagName
			}
		}

		keys = append(keys, fieldKey{
			index: f,
			key:   key,
		})
	}

	m := make([]map[string]interface{}, val.Len())
	for x := 0; x < val.Len(); x++ {
		elem := val.Index(x)

		if elem.Kind() == reflect.Ptr {
			if elem.IsNil() {
				return nil, ty, name, fmt.Errorf("nil struct pointer at index %d", x)
			}
			elem = elem.Elem()
		}

		row := make(map[string]interface{}, len(keys))
		for _, field := range keys {
			row[field.key] = elem.Field(field.index).Interface()
		}

		m[x] = row
	}

	return m, ty, name, nil
}

/*
fieldLookupKey extracts the JSON tag name or lowercase struct field name for field lookup.
*/
func fieldLookupKey(sf reflect.StructField) string {
	if tag, ok := sf.Tag.Lookup("json"); ok {
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" {
			return ""
		}
		if name != "" {
			return strings.ToLower(name)
		}
	}
	return strings.ToLower(sf.Name)
}

var timeType = reflect.TypeFor[time.Time]()

var dateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	time.DateTime,
	"2006-01-02 15:04:05.999999999 -0700 MST",
	"2006-01-02 15:04:05 -0700",
	"2006-01-02",
}

/*
numericInt64 attempts to convert a reflect.Value into an int64.
*/
func numericInt64(v reflect.Value) (int64, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return v.Int(), true

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := v.Uint()
		if n > math.MaxInt64 {
			return 0, false
		}
		return int64(n), true

	case reflect.String:
		n, err := strconv.ParseInt(v.String(), 10, 64)
		return n, err == nil
	}

	return 0, false
}

/*
numericUint64 attempts to convert a reflect.Value into a uint64.
*/
func numericUint64(v reflect.Value) (uint64, bool) {
	switch v.Kind() {
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return v.Uint(), true

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := v.Int()
		if n < 0 {
			return 0, false
		}
		return uint64(n), true

	case reflect.String:
		n, err := strconv.ParseUint(v.String(), 10, 64)
		return n, err == nil
	}

	return 0, false
}

/*
numericFloat64 attempts to convert a reflect.Value into a float64.
*/
func numericFloat64(v reflect.Value) (float64, bool) {
	switch v.Kind() {
	case reflect.Float32, reflect.Float64:
		return v.Float(), true

	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint()), true

	case reflect.String:
		n, err := strconv.ParseFloat(v.String(), 64)
		return n, err == nil
	}

	return 0, false
}

/*
assignValue assigns an interface value to a reflect.Value destination with type conversion.
*/
func assignValue(dst reflect.Value, value interface{}) error {
	if !dst.CanSet() {
		return fmt.Errorf("destination cannot be set")
	}

	if value == nil {
		dst.SetZero()
		return nil
	}

	// Handle pointer destinations.
	if dst.Kind() == reflect.Pointer {
		if dst.Type().Elem() == timeType {
			// Preserve existing time.Time values.
			if t, ok := value.(time.Time); ok {
				dst.Set(reflect.ValueOf(&t))
				return nil
			}

			if t, ok := value.(*time.Time); ok {
				if t == nil {
					dst.SetZero()
				} else {
					dst.Set(reflect.ValueOf(t))
				}
				return nil
			}
		}

		elem := reflect.New(dst.Type().Elem())

		if err := assignValue(elem.Elem(), value); err != nil {
			return err
		}

		dst.Set(elem)
		return nil
	}

	// Handle time.Time.
	if dst.Type() == timeType {
		switch v := value.(type) {
		case time.Time:
			dst.Set(reflect.ValueOf(v))
			return nil

		case *time.Time:
			if v == nil {
				dst.SetZero()
				return nil
			}
			dst.Set(reflect.ValueOf(*v))
			return nil
		}

		raw := fmt.Sprintf("%v", value)

		for _, layout := range dateLayouts {
			t, err := time.Parse(layout, raw)
			if err == nil {
				dst.Set(reflect.ValueOf(t))
				return nil
			}
		}

		return fmt.Errorf("cannot parse %q as time.Time", raw)
	}

	src := reflect.ValueOf(value)

	// Direct assignment.
	if src.Type().AssignableTo(dst.Type()) {
		dst.Set(src)
		return nil
	}

	// String.
	if dst.Kind() == reflect.String {
		dst.SetString(fmt.Sprintf("%v", value))
		return nil
	}

	// Boolean.
	if dst.Kind() == reflect.Bool {
		b, err := strconv.ParseBool(fmt.Sprintf("%v", value))
		if err != nil {
			return fmt.Errorf("cannot convert %v to bool: %w", value, err)
		}
		dst.SetBool(b)
		return nil
	}

	// Numeric conversion.
	switch dst.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := numericInt64(src)
		if !ok || dst.OverflowInt(n) {
			return fmt.Errorf("cannot convert %v to %s", value, dst.Type())
		}
		dst.SetInt(n)
		return nil

	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, ok := numericUint64(src)
		if !ok || dst.OverflowUint(n) {
			return fmt.Errorf("cannot convert %v to %s", value, dst.Type())
		}
		dst.SetUint(n)
		return nil

	case reflect.Float32, reflect.Float64:
		n, ok := numericFloat64(src)
		if !ok || dst.OverflowFloat(n) {
			return fmt.Errorf("cannot convert %v to %s", value, dst.Type())
		}
		dst.SetFloat(n)
		return nil
	}

	// Other compatible types.
	if src.Type().ConvertibleTo(dst.Type()) {
		dst.Set(src.Convert(dst.Type()))
		return nil
	}

	return fmt.Errorf("cannot assign %T to %s", value, dst.Type())
}

/*
ToStructArray populates a destination slice pointer with structs from a slice of maps.
*/
func ToStructArray(m []map[string]interface{}, dest interface{}) error {
	rv := reflect.ValueOf(dest)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("destination must be a non-nil pointer to a slice")
	}
	rv = rv.Elem()

	if rv.Kind() != reflect.Slice {
		return fmt.Errorf("requires slice, found %s", rv.Kind())
	}

	sliceType := rv.Type()
	structType := sliceType.Elem()

	if structType.Kind() != reflect.Struct {
		return fmt.Errorf("requires struct elements, found %s", structType.Kind())
	}

	result := reflect.MakeSlice(sliceType, len(m), len(m))

	for x, record := range m {
		normalized := make(map[string]interface{}, len(record))

		for k, v := range record {
			normalized[strings.ToLower(k)] = v
		}

		item := result.Index(x)

		for y := 0; y < structType.NumField(); y++ {
			field := structType.Field(y)

			// Skip unexported fields.
			if field.PkgPath != "" {
				continue
			}

			key := fieldLookupKey(field)

			if key == "" {
				continue
			}

			value, ok := normalized[key]

			if !ok {
				fallback := strings.ToLower(field.Name)
				value, ok = normalized[fallback]
			}

			if !ok {
				continue
			}

			if err := assignValue(item.Field(y), value); err != nil {
				return fmt.Errorf(
					"record %d, field %s: %w",
					x, field.Name, err,
				)
			}
		}
	}

	rv.Set(result)

	return nil
}

/*
MakeStruct dynamically creates a new struct instance from a map of field names and values.
*/
func MakeStruct(m map[string]interface{}, ty reflect.Type) interface{} {
	val := make([]reflect.StructField, 0, len(m))
	for k, v := range m {
		val = append(val, reflect.StructField{
			Name: k,
			Type: reflect.TypeOf(v),
		})
	}
	res := reflect.New(reflect.StructOf(val)).Elem()
	return res.Interface()
}

/*
MapKeys returns all keys from a map as a string slice.
*/
func MapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

/*
SortKeys returns all keys from a map sorted alphabetically as a string slice.
*/
func SortKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

/*
TypeEquals checks if data is assignable to the type of compare.
*/
func TypeEquals(data any, compare any) bool {
	if data == nil && compare == nil {
		return true
	} else if data == nil && compare != nil {
		return false
	}
	return reflect.TypeOf(data).AssignableTo(reflect.TypeOf(compare))
}

/*
ParseAny parses raw SQL bytes into an inferred scalar type (int64, float64, bool, or string).
*/
func ParseAny(byt sql.RawBytes) any {
	str := string(byt)

	if val, err := strconv.ParseInt(str, 10, 64); err == nil {
		return val
	} else if val, err := strconv.ParseFloat(str, 64); err == nil {
		return val
	} else if val, err := strconv.ParseBool(str); err == nil {
		return val
	} else if byt == nil {
		return nil
	} else {
		return str
	}
}

/*
ParseAnyStr parses a string into an inferred scalar type (int64, float64, bool, or string).
*/
func ParseAnyStr(str string) any {
	trimmed := strings.Trim(str, " ")
	if val, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return val
	} else if val, err := strconv.ParseFloat(trimmed, 64); err == nil {
		return val
	} else if val, err := strconv.ParseBool(trimmed); err == nil {
		return val
	} else {
		return str
	}
}

/*
NilErrors evaluates a 2D error slice and returns the first non-nil error encountered.
*/
func NilErrors(v [][]error) error {
	var err error
	for _, v := range v {
		if len(v) >= 2 {
			if v[0] != nil {
				err = v[1]
				break
			}
		} else if len(v) == 1 {
			if v[0] != nil {
				err = v[0]
				break
			}
		}
	}
	return err
}
