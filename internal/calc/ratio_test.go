package calc

import (
	"math"
	"strings"
	"testing"
)

func assertClose(t *testing.T, got, want, tol float64, label string) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s: got %.12f, want %.12f (diff %.12g > tol %.12g)", label, got, want, math.Abs(got-want), tol)
	}
}

func findRate(t *testing.T, rates []ItemRate, name string) ItemRate {
	t.Helper()
	for _, r := range rates {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("item rate %q not found in %+v", name, rates)
	return ItemRate{}
}

func TestCalcRatio_FoundryBaseProductivityAndCatalyst(t *testing.T) {
	eng := loadSampleEngine(t)

	// Foundry: crafting_speed=4.0, base_effect productivity=+0.5, energy_usage=2500kW.
	// casting-iron: energy_required=3.2s, 20 molten-iron -> 2 iron-plate.
	// With +50% productivity: outputPerCycle = 2 * 1.5 = 3.
	// cycleTime = 3.2 / 4.0 = 0.8s -> ratePerMachine = 3 / 0.8 = 3.75/s.
	// Target 15/s -> machinesNeeded = 4.0, cyclesPerSec = 5.0, molten-iron = 100/s, power = 10000kW.
	res, err := eng.CalcRatio(RatioRequest{
		Recipe:       "casting-iron",
		TargetPerSec: 15.0,
	})
	if err != nil {
		t.Fatalf("CalcRatio(casting-iron) failed: %v", err)
	}
	if res.Machine != "foundry" {
		t.Fatalf("expected auto-picked foundry, got %q", res.Machine)
	}
	assertClose(t, res.EffectiveSpeed, 4.0, 1e-6, "EffectiveSpeed")
	assertClose(t, res.ProductivityBonus, 0.5, 1e-6, "ProductivityBonus")
	assertClose(t, res.MachinesNeeded, 4.0, 1e-6, "MachinesNeeded")
	assertClose(t, res.PowerKW, 10000.0, 1e-6, "PowerKW")
	assertClose(t, findRate(t, res.InputsPerSec, "molten-iron").Amount, 100.0, 1e-6, "molten-iron input")
	assertClose(t, findRate(t, res.OutputsPerSec, "iron-plate").Amount, 15.0, 1e-6, "iron-plate output")
}

func TestCalcRatio_IgnoredByProductivityAndKovarex(t *testing.T) {
	eng := loadSampleEngine(t)

	// Kovarex: 40 U-235 + 5 U-238 -> 41 U-235 (ignored_by_productivity=40) + 2 U-238 (ignored_by_productivity=2).
	// Chemical plant (speed 1.0) + 2x prod-mod-3 (+0.2 prod, -0.3 speed, +1.6 consumption).
	// Effective speed = 1.0 * (1 - 0.3) = 0.7 -> cycleTime = 60 / 0.7.
	// U-235 output/cycle = (41-40)*(1+0.2) + 40 = 41.2.
	// U-238 output/cycle = (2-2)*(1+0.2) + 2 = 2.0 (fully exempt!).
	res, err := eng.CalcRatio(RatioRequest{
		Recipe:       "kovarex-enrichment-process",
		TargetPerSec: 1.0,
		Machine:      "chemical-plant",
		Modules:      []string{"productivity-module-3", "productivity-module-3"},
	})
	if err != nil {
		t.Fatalf("CalcRatio(kovarex) failed: %v", err)
	}
	assertClose(t, res.ProductivityBonus, 0.2, 1e-6, "ProductivityBonus")
	assertClose(t, res.EffectiveSpeed, 0.7, 1e-6, "EffectiveSpeed")
	cyclesPerSec := 1.0 / 41.2
	wantMachines := cyclesPerSec * (60.0 / 0.7)
	assertClose(t, res.MachinesNeeded, wantMachines, 1e-6, "MachinesNeeded")
	assertClose(t, findRate(t, res.OutputsPerSec, "uranium-235").Amount, 1.0, 1e-6, "U-235 output")
	assertClose(t, findRate(t, res.OutputsPerSec, "uranium-238").Amount, 2.0*cyclesPerSec, 1e-6, "U-238 exempt output")
	assertClose(t, res.PowerKW, 210.0*(1+1.6)*wantMachines, 1e-6, "PowerKW")
}

func TestCalcRatio_BeaconProfileDiminishingReturns(t *testing.T) {
	eng := loadSampleEngine(t)

	// Verify beacon profile array diminishing returns for n=1, n=2, n=4, and clamping beyond profile length (n=20).
	// Beacon: distribution_effectivity=1.5, profile=[1.0, 0.7071, 0.5773, 0.5, ..., 0.3536].
	// Each beacon holds 2x speed-module-3 (each +0.5 speed -> +1.0 speed per beacon).
	cases := []struct {
		n            int
		profileEntry float64
	}{
		{1, 1.0},
		{2, 0.7071},
		{4, 0.5},
		{20, 0.3536},
	}
	var prevPerBeaconGain float64
	for i, tc := range cases {
		res, err := eng.CalcRatio(RatioRequest{
			Recipe:        "iron-gear-wheel",
			TargetPerSec:  10.0,
			Machine:       "assembling-machine-3",
			BeaconCount:   tc.n,
			BeaconModules: []string{"speed-module-3", "speed-module-3"},
		})
		if err != nil {
			t.Fatalf("n=%d failed: %v", tc.n, err)
		}
		totalSpeedBonus := 1.5 * float64(tc.n) * tc.profileEntry * (0.5 + 0.5)
		wantSpeed := 1.25 * (1.0 + totalSpeedBonus)
		assertClose(t, res.EffectiveSpeed, wantSpeed, 1e-6, "EffectiveSpeed")
		perBeaconGain := totalSpeedBonus / float64(tc.n)
		if i > 0 && perBeaconGain >= prevPerBeaconGain {
			t.Fatalf("expected diminishing per-beacon gain: n=%d gave %f >= prev %f", tc.n, perBeaconGain, prevPerBeaconGain)
		}
		prevPerBeaconGain = perBeaconGain
	}
}

func TestCalcRatio_SharedProbabilityAndQualityAndMultiProduct(t *testing.T) {
	eng := loadSampleEngine(t)

	// Shared probability: scrap-recycling yields holmium-ore with slice [0.0, 0.01] => 0.01/cycle.
	// Recycler speed=0.5, energy_required=0.2 => cycleTime=0.4s => 0.025 holmium-ore/s per recycler.
	// Legendary quality (level=5): speed multiplier = 1 + 0.3*5 = 2.5 => effective speed = 1.25 => cycleTime = 0.16s.
	// Rate per legendary recycler = 0.01 / 0.16 = 0.0625/s => 1.0/s needs 16.0 recyclers.
	res, err := eng.CalcRatio(RatioRequest{
		Recipe:        "scrap-recycling",
		TargetProduct: "holmium-ore",
		TargetPerSec:  1.0,
		Quality:       "legendary",
	})
	if err != nil {
		t.Fatalf("CalcRatio(scrap-recycling) failed: %v", err)
	}
	assertClose(t, res.EffectiveSpeed, 1.25, 1e-6, "legendary recycler EffectiveSpeed")
	assertClose(t, res.MachinesNeeded, 16.0, 1e-6, "MachinesNeeded")
	assertClose(t, findRate(t, res.InputsPerSec, "scrap").Amount, 100.0, 1e-6, "scrap input")
	assertClose(t, findRate(t, res.OutputsPerSec, "holmium-ore").Amount, 1.0, 1e-6, "holmium-ore output")
	assertClose(t, findRate(t, res.OutputsPerSec, "iron-gear-wheel").Amount, 20.0, 1e-6, "iron-gear-wheel byproduct")

	// Multi-product target resolution: main_product > same-name > first-listed.
	mainRes, err := eng.CalcRatio(RatioRequest{Recipe: "dual-product-main", TargetPerSec: 3.0})
	if err != nil {
		t.Fatalf("dual-product-main failed: %v", err)
	}
	assertClose(t, findRate(t, mainRes.OutputsPerSec, "beta-item").Amount, 3.0, 1e-6, "main_product beta-item")

	fallbackRes, err := eng.CalcRatio(RatioRequest{Recipe: "dual-product-fallback", TargetPerSec: 5.0})
	if err != nil {
		t.Fatalf("dual-product-fallback failed: %v", err)
	}
	assertClose(t, findRate(t, fallbackRes.OutputsPerSec, "first-item").Amount, 5.0, 1e-6, "first-listed fallback")

	// Explicit TargetProduct overrides main_product.
	overrideRes, err := eng.CalcRatio(RatioRequest{
		Recipe:        "dual-product-main",
		TargetProduct: "alpha-item",
		TargetPerSec:  2.0,
	})
	if err != nil {
		t.Fatalf("explicit TargetProduct failed: %v", err)
	}
	assertClose(t, findRate(t, overrideRes.OutputsPerSec, "alpha-item").Amount, 2.0, 1e-6, "override alpha-item")
}

func TestCalcRatio_ValidationErrors(t *testing.T) {
	eng := loadSampleEngine(t)

	cases := []struct {
		name    string
		req     RatioRequest
		wantErr string
	}{
		{
			name:    "unknown recipe",
			req:     RatioRequest{Recipe: "no-such-recipe", TargetPerSec: 1},
			wantErr: "no recipe found",
		},
		{
			name:    "non-positive rate",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 0},
			wantErr: "target_per_sec",
		},
		{
			name:    "incompatible machine",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, Machine: "electric-furnace"},
			wantErr: "cannot craft",
		},
		{
			name:    "too many modules",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, Machine: "assembling-machine-2", Modules: []string{"speed-module-3", "speed-module-3", "speed-module-3"}},
			wantErr: "module slot",
		},
		{
			name:    "disallowed beneficial module effect",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, Machine: "assembling-machine-2", Modules: []string{"quality-module-3"}},
			wantErr: "quality",
		},
		{
			name:    "beacon count without beacon modules",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, BeaconCount: 2},
			wantErr: "beacon_modules",
		},
		{
			name:    "productivity module in beacon disallowed",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, BeaconCount: 1, BeaconModules: []string{"productivity-module-3"}},
			wantErr: "productivity",
		},
		{
			name:    "unknown quality",
			req:     RatioRequest{Recipe: "iron-gear-wheel", TargetPerSec: 1, Quality: "mythic"},
			wantErr: "quality",
		},
		{
			name:    "unknown target product",
			req:     RatioRequest{Recipe: "dual-product-main", TargetProduct: "missing", TargetPerSec: 1},
			wantErr: "has no result",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := eng.CalcRatio(tc.req)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestCalcRatio_PowerUnitsAndEfficiencyFloor(t *testing.T) {
	cases := []struct {
		raw    string
		wantKW float64
		ok     bool
	}{
		{"500W", 0.5, true},
		{"150kW", 150.0, true},
		{"2MW", 2000.0, true},
		{"1.5GW", 1_500_000.0, true},
		{"invalid", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseEnergyUsageKW(tc.raw)
		if ok != tc.ok {
			t.Fatalf("parseEnergyUsageKW(%q) ok=%v want %v", tc.raw, ok, tc.ok)
		}
		if ok {
			assertClose(t, got, tc.wantKW, 1e-6, tc.raw)
		}
	}

	eng := loadSampleEngine(t)
	// 3x efficiency-module-3 (-1.5 consumption) floors at -80% (0.2x base power).
	// electromagnetic-plant is 2MW (2000kW), speed 2.0, base prod +0.5.
	// electronic-circuit: 0.5s, 1 output * 1.5 = 1.5 per 0.25s = 6/s per machine.
	// Target 6/s -> 1.0 machine -> 2000kW * 0.2 = 400kW.
	res, err := eng.CalcRatio(RatioRequest{
		Recipe:       "electronic-circuit",
		TargetPerSec: 6.0,
		Machine:      "electromagnetic-plant",
		Modules:      []string{"efficiency-module-3", "efficiency-module-3", "efficiency-module-3"},
	})
	if err != nil {
		t.Fatalf("CalcRatio efficiency floor failed: %v", err)
	}
	assertClose(t, res.MachinesNeeded, 1.0, 1e-6, "MachinesNeeded")
	assertClose(t, res.PowerKW, 400.0, 1e-6, "PowerKW at -80% floor")
}
