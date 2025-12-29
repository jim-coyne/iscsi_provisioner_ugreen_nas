package controllers

import (
	"testing"
)

func TestContainsFinalizer(t *testing.T) {
	testCases := []struct {
		name       string
		finalizers []string
		search     string
		expected   bool
	}{
		{
			name:       "empty list",
			finalizers: []string{},
			search:     "test-finalizer",
			expected:   false,
		},
		{
			name:       "finalizer present",
			finalizers: []string{"other", "iscsi-nas.storage.openshift.io/cleanup", "another"},
			search:     "iscsi-nas.storage.openshift.io/cleanup",
			expected:   true,
		},
		{
			name:       "finalizer not present",
			finalizers: []string{"other", "another"},
			search:     "iscsi-nas.storage.openshift.io/cleanup",
			expected:   false,
		},
		{
			name:       "nil list",
			finalizers: nil,
			search:     "test",
			expected:   false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := containsFinalizer(tc.finalizers, tc.search)
			if result != tc.expected {
				t.Errorf("expected %v, got %v", tc.expected, result)
			}
		})
	}
}

func TestRemoveFinalizer(t *testing.T) {
	testCases := []struct {
		name       string
		finalizers []string
		remove     string
		expected   []string
	}{
		{
			name:       "remove existing finalizer",
			finalizers: []string{"a", "b", "c"},
			remove:     "b",
			expected:   []string{"a", "c"},
		},
		{
			name:       "remove non-existing finalizer",
			finalizers: []string{"a", "b", "c"},
			remove:     "d",
			expected:   []string{"a", "b", "c"},
		},
		{
			name:       "remove from empty list",
			finalizers: []string{},
			remove:     "a",
			expected:   []string{},
		},
		{
			name:       "remove the iscsi finalizer",
			finalizers: []string{"kubernetes.io/pv-protection", finalizerName},
			remove:     finalizerName,
			expected:   []string{"kubernetes.io/pv-protection"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := removeFinalizer(tc.finalizers, tc.remove)
			if len(result) != len(tc.expected) {
				t.Errorf("expected length %d, got %d", len(tc.expected), len(result))
				return
			}
			for i, v := range result {
				if v != tc.expected[i] {
					t.Errorf("at index %d: expected %s, got %s", i, tc.expected[i], v)
				}
			}
		})
	}
}

func TestFinalizerName(t *testing.T) {
	expected := "iscsi-nas.storage.openshift.io/cleanup"
	if finalizerName != expected {
		t.Errorf("expected finalizer name %s, got %s", expected, finalizerName)
	}
}
