package nas

import (
	"testing"
)

func TestLUNInfo(t *testing.T) {
	lunInfo := &LUNInfo{
		TargetIQN: "iqn.2025-12.local.nas:test-lun",
		LunID:     0,
		Portal:    "192.168.1.100:3260",
		LunPath:   "/volume1/@iscsi/LUN/thick/test-lun/lun.img",
	}

	if lunInfo.TargetIQN == "" {
		t.Error("TargetIQN should not be empty")
	}

	if lunInfo.Portal == "" {
		t.Error("Portal should not be empty")
	}
}

func TestBackstoreNameConversion(t *testing.T) {
	testCases := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "simple name",
			input:    "testlun",
			expected: "testlun",
		},
		{
			name:     "name with dashes",
			input:    "pvc-1234-5678-abcd",
			expected: "pvc_1234_5678_abcd",
		},
		{
			name:     "uuid style name",
			input:    "pvc-abc12345-def6-7890-ghij-klmnopqrstuv",
			expected: "pvc_abc12345_def6_7890_ghij_klmnopqrstuv",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Replicate the conversion logic from client.go
			result := convertToBackstoreName(tc.input)
			if result != tc.expected {
				t.Errorf("expected %s, got %s", tc.expected, result)
			}
		})
	}
}

// Helper function to test backstore name conversion
func convertToBackstoreName(name string) string {
	result := ""
	for _, c := range name {
		if c == '-' {
			result += "_"
		} else {
			result += string(c)
		}
	}
	return result
}

func TestDefaultConstants(t *testing.T) {
	if defaultLUNPath != "/volume1/@iscsi/LUN/thick" {
		t.Errorf("unexpected default LUN path: %s", defaultLUNPath)
	}

	if iscsiPort != 3260 {
		t.Errorf("unexpected iSCSI port: %d", iscsiPort)
	}
}
