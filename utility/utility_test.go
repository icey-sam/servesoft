package utility_test

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/icey-sam/servesoft/v2/examples"
	"github.com/icey-sam/servesoft/v2/utility"
)

type Animal struct {
	Id    int64
	Niche string
	Color string
	Age   int64
}

type Case struct {
	flat int64
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name    string
		data    interface{}
		wantErr bool
		msg     string
	}{
		{
			name:    "valid",
			data:    examples.Food{Name: "Beans"},
			wantErr: false,
		},
		{
			name:    "missing name",
			data:    examples.Food{},
			wantErr: true,
			msg:     "name is required",
		},
		{
			name:    "incomplete animal",
			data:    Animal{Id: 1, Niche: "Forest", Color: "gray", Age: 2},
			wantErr: false,
		},
	}

	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			err := utility.Validate(v.data)
			if (err != nil) != v.wantErr {
				t.Errorf("Validate() got = %v, wantErr %v", err, v.wantErr)
				return
			}
			if v.wantErr && !strings.Contains(err.Error(), v.msg) {
				t.Errorf("Validate() error message = %v, msg to contain %v", err, v.msg)
			}
		})
	}
}

func TestToMap(t *testing.T) {
	tests := []struct {
		name     string
		input    interface{}
		wantType reflect.Type
		wantName string
		wantErr  bool
	}{
		{
			name:     "simple struct",
			input:    Animal{Id: 1, Niche: "Forest", Color: "gray", Age: 2},
			wantType: reflect.TypeOf(Animal{}),
			wantName: "animal",
			wantErr:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, gotType, gotName, err := utility.ToMap(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("ToMap() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if gotType != tt.wantType {
				t.Errorf("ToMap() gotType = %v, want %v", gotType, tt.wantType)
			}
			if gotName != tt.wantName {
				t.Errorf("ToMap() gotName = %v, want %v", gotName, tt.wantName)
			}
		})
	}
}

func BenchmarkToMap(b *testing.B) {
	for i := 0; i < b.N; i++ {
		utility.ToMap(Animal{Id: 1, Niche: "Forest", Color: "gray", Age: 2})
	}
}

func TestToStruct(t *testing.T) {
	tests := []struct {
		name     string
		inputMap map[string]interface{}
		outPtr   interface{}
		wantErr  bool
	}{
		{
			name:     "simple valid",
			inputMap: map[string]interface{}{"Id": 1, "Niche": "Forest", "Color": "gray", "Age": 2},
			outPtr:   &Animal{},
			wantErr:  false,
		},
		{
			name:     "wrong map field",
			inputMap: map[string]interface{}{"Id": 1, "Niche": 34, "Color": "gray", "Aged": 2},
			outPtr:   &Animal{},
			wantErr:  true,
		},
		{
			name:     "wrong ptr (missing required fields)",
			inputMap: map[string]interface{}{"Id": 1},
			outPtr:   &Animal{},
			wantErr:  true,
		},
	}

	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			err := utility.ToStruct(v.inputMap, v.outPtr)
			if (err != nil) != v.wantErr {
				t.Errorf("ToStruct() error = %v, wantErr %v", err, v.wantErr)
				return
			}

			if !v.wantErr {
				ptr := v.outPtr.(*Animal)
				if reflect.TypeOf(*ptr).NumField() != 4 {
					t.Errorf("ToStruct() error = %v", "field mismatch")
				}
			}

		})
	}
}

func TestToMapArray(t *testing.T) {
	tests := []struct {
		name       string
		data       interface{}
		wantErr    bool
		errMessage string
		wantLen    int
		wantName   string
	}{
		{
			name: "valid slice of animals",
			data: &[]Animal{
				{Id: 1, Niche: "Forest", Color: "Gray", Age: 2},
				{Id: 2, Niche: "Savannah", Color: "Brown", Age: 5},
			},
			wantErr:  false,
			wantLen:  2,
			wantName: "animal",
		},
		{
			name:       "not a pointer",
			data:       []Animal{{Id: 1, Niche: "Forest", Color: "Gray", Age: 2}},
			wantErr:    true,
			errMessage: "requires non-nil pointer to slice",
		},
		{
			name:       "not a slice",
			data:       &Animal{Id: 1, Niche: "Forest", Color: "Gray", Age: 2},
			wantErr:    true,
			errMessage: "requires pointer to slice",
		},
		{
			name:       "not struct slice",
			data:       &[]int{1, 2, 3},
			wantErr:    true,
			errMessage: "requires slice of struct",
		},
		{
			name:     "empty slice",
			data:     &[]Animal{},
			wantErr:  false,
			wantLen:  0,
			wantName: "animal",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, ty, name, err := utility.ToMapArray(tt.data)

			if (err != nil) != tt.wantErr {
				t.Errorf("ToMapArray() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if tt.wantErr {
				if !strings.Contains(err.Error(), tt.errMessage) {
					t.Errorf("expected error message to contain %q, got %v", tt.errMessage, err.Error())
				}
				return
			}

			// check type kind
			if ty.Kind() != reflect.Struct {
				t.Errorf("expected struct kind, got %v", ty.Kind())
			}

			// check struct name
			if name != tt.wantName {
				t.Errorf("expected name %q, got %q", tt.wantName, name)
			}

			// check length
			if len(m) != tt.wantLen {
				t.Errorf("expected map length %d, got %d", tt.wantLen, len(m))
			}

			// check data correctness if not empty
			if tt.wantLen > 0 {
				first := m[0]
				if first["Niche"] != "Forest" || first["Color"] != "Gray" || first["Age"] != int64(2) {
					t.Errorf("unexpected first element: %#v", first)
				}
			}
		})
	}
}

func makeAnimals(n int) []Animal {
	animals := make([]Animal, n)
	for i := 0; i < n; i++ {
		animals[i] = Animal{
			Id:    int64(i),
			Niche: "Forest",
			Color: "Gray",
			Age:   int64(i % 10),
		}
	}
	return animals
}

func BenchmarkToMapArray(b *testing.B) {
	sizes := []int{10, 100, 1000, 10000}

	for _, size := range sizes {
		b.Run(
			// name of sub-benchmark
			// e.g. "size=1000"
			"size="+fmt.Sprint(size),
			func(b *testing.B) {
				data := makeAnimals(size)
				for i := 0; i < b.N; i++ {
					_, _, _, err := utility.ToMapArray(&data)
					if err != nil {
						b.Fatalf("unexpected error: %v", err)
					}
				}
			},
		)
	}
}

func TestToStructArray(t *testing.T) {
	tests := []struct {
		name          string
		inputMapSlice []map[string]interface{}
		outPtr        interface{}
		wantErr       bool
	}{
		{
			name:          "simple valid",
			inputMapSlice: []map[string]interface{}{{"Id": 1, "Niche": "Forest", "Color": "gray", "Age": 2}, {"Id": 2, "Niche": "mountain", "Color": "dark", "Age": 5}},
			outPtr:        &[]Animal{},
			wantErr:       false,
		},
		{
			name:          "wrong map field (assign type error)",
			inputMapSlice: []map[string]interface{}{{"Id": "not-an-int", "Niche": "Forest", "Color": "gray", "Age": 2}},
			outPtr:        &[]Animal{},
			wantErr:       true,
		},
		{
			name:          "wrong ptr (not a pointer to slice)",
			inputMapSlice: []map[string]interface{}{{"Id": 1}},
			outPtr:        []Animal{},
			wantErr:       true,
		},
	}

	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			err := utility.ToStructArray(v.inputMapSlice, v.outPtr)
			if (err != nil) != v.wantErr {
				t.Errorf("ToStructArray() error = %v, wantErr %v", err, v.wantErr)
				return
			}

		})
	}
}

func TestTypeEquals(t *testing.T) {
	tests := []struct {
		name      string
		data      any
		compare   any
		wantEqual bool
	}{
		{
			name:      "same type",
			data:      10,
			compare:   10,
			wantEqual: true,
		},
		{
			name:      "different type",
			data:      "hello",
			compare:   10,
			wantEqual: false,
		},
		// {
		// 	name:      "same underlying type",
		// 	data:      int32(10),
		// 	compare:   10,
		// 	wantEqual: true,
		// },
		{
			name:      "pointer vs non-pointer",
			data:      reflect.Ptr,
			compare:   10,
			wantEqual: false,
		},
		{
			name:      "interface vs concrete type",
			data:      12,
			compare:   interface{}(12),
			wantEqual: true,
		},
		{
			name:      "nil vs nil",
			data:      nil,
			compare:   nil,
			wantEqual: true,
		},
		{
			name:      "nil vs non-nil",
			data:      nil,
			compare:   10,
			wantEqual: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotEqual := utility.TypeEquals(tt.data, tt.compare)
			if gotEqual != tt.wantEqual {
				t.Errorf("TypeEquals(%v, %v) = %v, want %v", tt.data, tt.compare, gotEqual, tt.wantEqual)
			}
		})
	}
}

func TestParseAny(t *testing.T) {
	tests := []struct {
		name    string
		input   sql.RawBytes
		want    any
		wantErr bool
	}{
		{
			name:    "valid int",
			input:   []byte("123"),
			want:    int64(123),
			wantErr: false,
		},
		{
			name:    "valid float",
			input:   []byte("3.14"),
			want:    float64(3.14),
			wantErr: false,
		},
		{
			name:    "valid bool (lowercase)",
			input:   []byte("true"),
			want:    true,
			wantErr: false,
		},
		{
			name:    "valid bool (uppercase)",
			input:   []byte("TRUE"),
			want:    true,
			wantErr: false,
		},
		{
			name:    "valid bool int",
			input:   []byte("20"),
			want:    false,
			wantErr: true,
		},
		{
			name:    "nil byte slice",
			input:   nil,
			want:    nil,
			wantErr: false,
		},
		{
			name:    "empty string",
			input:   []byte(""),
			want:    "",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := utility.ParseAny(tt.input)

			if !reflect.DeepEqual(got, tt.want) && !tt.wantErr {
				t.Errorf("ParseAny() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseAnyStr(t *testing.T) {
	type testCase struct {
		input    string
		expected any
	}

	testCases := []testCase{
		// Integer parsing
		{"123", int64(123)},
		{"-456", int64(-456)},
		{"0", int64(0)},
		{"  100  ", int64(100)},

		// Float parsing
		{"3.14159", float64(3.14159)},
		{"-2.5e-3", float64(-0.0025)},
		{"1.2345000", float64(1.2345)},

		// Boolean parsing
		{"true", true},
		{"false", false},
		{"TRUE", true},
		{"  FALSE  ", false},

		// Returning original string
		{"hello", "hello"},
		{"12.3abc", "12.3abc"},
		{"true123", "true123"},
		{"", ""},
	}

	for _, tc := range testCases {
		result := utility.ParseAnyStr(tc.input)
		if result != tc.expected {
			t.Errorf("ParseAnyStr(%q) = %v, expected %v", tc.input, result, tc.expected)
		}
	}
}
