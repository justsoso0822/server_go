package sign

import (
	"math"
	"testing"
)

func TestFormatNumber(t *testing.T) {
	cases := []struct {
		name string
		in   float64
		want string
	}{
		{"整数", 100000000, "100000000"},
		{"小数", 1.5, "1.5"},
		{"负小数", -2.5, "-2.5"},
		{"零", 0, "0"},
		{"负零", math.Copysign(0, -1), "0"},
		{"0.1", 0.1, "0.1"},
		{"123.456", 123.456, "123.456"},
		{"1e-6", 1e-6, "0.000001"},
		{"1e-7", 1e-7, "1e-7"},
		{"1e20", 1e20, "100000000000000000000"},
		{"1e21", 1e21, "1e+21"},
		{"1e22", 1e22, "1e+22"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatNumber(c.in, 64); got != c.want {
				t.Fatalf("formatNumber(%v) = %q, 期望 %q", c.in, got, c.want)
			}
		})
	}
}

func TestFormatValueFloat32(t *testing.T) {
	cases := []struct {
		in   float32
		want string
	}{
		{100000000, "100000000"},
		{0.1, "0.1"},
		{1.5, "1.5"},
		{1e-7, "1e-7"},
		{-2.5, "-2.5"},
	}
	for _, c := range cases {
		if got := formatValue(c.in); got != c.want {
			t.Errorf("formatValue(float32(%v)) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

func TestBuildParamsFloat(t *testing.T) {
	got := BuildParams(map[string]any{
		"n": 100000000.0,
		"f": 1.5,
		"z": 1e-7,
	})
	want := "f=1.5&n=100000000&z=1e-7"
	if got != want {
		t.Fatalf("BuildParams() = %q, 期望 %q", got, want)
	}
}
