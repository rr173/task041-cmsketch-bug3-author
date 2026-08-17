package cmsketch

import "testing"

func TestProbeCreateFromBudgetPreservesSeed(t *testing.T) {
	svc := NewService()
	info, err := svc.CreateFromBudget(0.1, 0.1, 42)
	if err != nil {
		t.Fatalf("CreateFromBudget: %v", err)
	}
	if info.Seed != 42 {
		t.Fatalf("seed=%d want 42", info.Seed)
	}
}
