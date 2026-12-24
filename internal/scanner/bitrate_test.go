package scanner

import "testing"

// Faixa de 0,4 s (comum em interlúdios) já derrubou o processo com divisão por
// zero; o cálculo precisa devolver 0 em vez de panicar.
func TestBitrateBpsDuraçãoSubSegundo(t *testing.T) {
	for _, ms := range []int64{0, 1, 444, 999, -10} {
		if got := bitrateBps(123456, ms); got != 0 {
			t.Fatalf("bitrateBps(123456, %d) = %d, quer 0", ms, got)
		}
	}
	if got := bitrateBps(125000, 1000); got != 1000000 {
		t.Fatalf("bitrateBps(125000, 1000) = %d, quer 1000000", got)
	}
	if got := bitrateBps(0, 5000); got != 0 {
		t.Fatalf("bitrateBps(0, 5000) = %d, quer 0", got)
	}
}
