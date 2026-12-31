package memory

import (
	"errors"
	"testing"
)

func TestDisambiguateNameStopsOnLookupError(t *testing.T) {
	boom := errors.New("context canceled")
	calls := 0
	_, err := disambiguateName("Atlas", 64, func(string) (bool, error) {
		calls++
		return false, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected lookup error %v, got %v", boom, err)
	}
	if calls != 1 {
		t.Fatalf("expected disambiguateName to stop after first error, got %d calls", calls)
	}
}
