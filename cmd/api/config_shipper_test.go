package main

import "testing"

func TestLoadShipperConfig(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		want     shipperConfig
		problems int
	}{
		{name: "defaults", want: shipperConfig{SSCCExtensionDigit: 1}},
		{
			name: "set",
			env:  map[string]string{"SHIPPER_GS1_COMPANY_PREFIX": "4012345", "SHIPPER_SSCC_EXTENSION_DIGIT": "3", "SSCC_CLOSE_GATE": "on"},
			want: shipperConfig{GS1CompanyPrefix: "4012345", SSCCExtensionDigit: 3, SSCCCloseGate: true},
		},
		{name: "short prefix", env: map[string]string{"SHIPPER_GS1_COMPANY_PREFIX": "123456"}, problems: 1},
		{name: "long prefix", env: map[string]string{"SHIPPER_GS1_COMPANY_PREFIX": "12345678901"}, problems: 1},
		{name: "digit zero", env: map[string]string{"SHIPPER_SSCC_EXTENSION_DIGIT": "0"}, problems: 1},
		{name: "two digits", env: map[string]string{"SHIPPER_SSCC_EXTENSION_DIGIT": "12"}, problems: 1},
		{name: "bad gate", env: map[string]string{"SSCC_CLOSE_GATE": "yes"}, problems: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, problems := loadShipperConfig(func(k string) string { return c.env[k] })
			if len(problems) != c.problems {
				t.Fatalf("problems = %v, want %d", problems, c.problems)
			}
			if c.problems == 0 && got != c.want {
				t.Fatalf("config = %+v, want %+v", got, c.want)
			}
		})
	}
}
