package mask

import (
	"strings"
	"testing"
	"time"
)

func TestLongInputs(t *testing.T) {
	for _, s := range []string{"a", "A1", "password", "eyJ", "http://", "\"", "=", "a.", " ", "\\", "İ", "?a=", "Bearer ", "cookie:"} {
		at := time.Now()
		x := strings.Repeat(s, 100000/len(s))
		Text(x)
		Block(x, 1000)
		if d := time.Since(at); d > 10*time.Second {
			t.Errorf("%q took %v", s, d)
		}
	}
}
