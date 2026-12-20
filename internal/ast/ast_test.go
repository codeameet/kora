package ast

import "testing"

func TestParseIntRaw(t *testing.T) {
	validCases := []struct {
		raw  string
		want uint64
	}{
		{"0", 0},
		{"010", 10}, // strictly base 10, never octal
		{"1_000_000", 1000000},
		{"0xFF", 255},
		{"0X1a_2B", 0x1a2b},
		{"0x1f32", 0x1f32},
		{"0x8000000000000000", 0x8000000000000000},
		{"0xffffffffffffffff", 0xffffffffffffffff},
		{"0b0", 0},
		{"0b1010_0101", 0xa5},
		{"0B1111", 15},
		{"9223372036854775808", 9223372036854775808},
	}
	for _, tc := range validCases {
		got, err := ParseIntRaw(tc.raw)
		if err != nil {
			t.Errorf("ParseIntRaw(%q) unexpected error: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseIntRaw(%q) = %d (0x%x), want %d (0x%x)", tc.raw, got, got, tc.want, tc.want)
		}
	}

	invalidCases := []string{
		"",
		"_",
		"0x",
		"0X",
		"0x_",
		"0b",
		"0B",
		"0b_",
		"0b2",
		"0xGG",
		"-1",
		"+1",
		"12u8",
	}
	for _, raw := range invalidCases {
		if _, err := ParseIntRaw(raw); err == nil {
			t.Errorf("ParseIntRaw(%q) expected error, got nil", raw)
		}
	}
}

func TestExternFuncDeclImplementsNode(t *testing.T) {
	var _ Node = (*ExternFuncDecl)(nil)
	var _ Node = (Attr{})
}
