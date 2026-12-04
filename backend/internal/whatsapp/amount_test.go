package whatsapp

import (
	"reflect"
	"testing"
)

func TestAmountsInText(t *testing.T) {
	tests := []struct {
		in   string
		want []int64
	}{
		{"beli es 2000", []int64{200000}},
		{"2.000", []int64{200000}},
		{"2,000", []int64{200000}},
		{"Rp2.000", []int64{200000}},
		{"rp 2000", []int64{200000}},
		{"IDR 2.000", []int64{200000}},
		{"2rb", []int64{200000}},
		{"2 ribu", []int64{200000}},
		{"2K", []int64{200000}},
		{"1,5jt", []int64{150000000}},
		{"1.5 juta", []int64{150000000}},
		{"54.500,00", []int64{5450000}},
		{"1.234.567", []int64{123456700}},
		{"50rb", []int64{5000000}},
		{"makan 35rb dan parkir 5000", []int64{3500000, 500000}},
		{"beli 2 gelas", []int64{}},
		{"2", []int64{}},
		{"dua ribu", []int64{}},
		{"tanggal 2026-12-03 jam 08:30", []int64{}},
		{"99999999999999999999", []int64{}},
		{"2000000000", []int64{}}, // 2 miliar rupiah = 2e11 minor > Max
	}
	for _, tt := range tests {
		got := AmountsInText(tt.in)
		if got == nil {
			got = []int64{}
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("AmountsInText(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestAmountStated(t *testing.T) {
	if !AmountStated("es 2rb", 200000) {
		t.Error("want stated")
	}
	if AmountStated("es 2rb", 300000) {
		t.Error("want not stated")
	}
}
