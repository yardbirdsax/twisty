package quality

import (
	"fmt"
	"testing"
)

// TestCurvatureColorLevel verifies the logarithmic score-to-level mapping.
func TestCurvatureColorLevel(t *testing.T) {
	// Score 0 (== minCurvature) → level 1 (faintest yellow, not green)
	// The spec uses score < minCurvature to return 0, so score==minCurvature proceeds
	// through the logarithmic path and returns 1.
	if got := CurvatureColorLevel(0, DefaultMinCurvature, DefaultMaxCurvature); got != 1 {
		t.Errorf("CurvatureColorLevel(0) = %d, want 1", got)
	}

	// Negative score → level 0
	if got := CurvatureColorLevel(-100, DefaultMinCurvature, DefaultMaxCurvature); got != 0 {
		t.Errorf("CurvatureColorLevel(-100) = %d, want 0", got)
	}

	// Score well above max → pct clamped to 1, produces same value as score=maxCurvature (~420)
	if got := CurvatureColorLevel(1e9, DefaultMinCurvature, DefaultMaxCurvature); got != 420 {
		t.Errorf("CurvatureColorLevel(1e9) = %d, want 420 (pct clamped to 1, log formula)", got)
	}

	// Score at max (8000) → pct=1, colorPct=1-1/10^0.75≈0.822, level=round(510*0.822)+1=420
	maxLevel := CurvatureColorLevel(DefaultMaxCurvature, DefaultMinCurvature, DefaultMaxCurvature)
	if maxLevel != 420 {
		t.Errorf("CurvatureColorLevel(%v) = %d, want 420", DefaultMaxCurvature, maxLevel)
	}

	// Midpoint at 2000 (pct=0.25) should be above 128 due to log scale compression
	midLevel := CurvatureColorLevel(2000, DefaultMinCurvature, DefaultMaxCurvature)
	if midLevel < 128 {
		t.Errorf("CurvatureColorLevel(2000) = %d, want >= 128 (log scale should compress high values)", midLevel)
	}

	// Verify monotonically increasing and always in [0, 511]
	prev := -1
	for _, score := range []float64{0, 100, 500, 1000, 2000, 3000, 4000, 5000} {
		level := CurvatureColorLevel(score, DefaultMinCurvature, DefaultMaxCurvature)
		if level < 0 || level > 511 {
			t.Errorf("CurvatureColorLevel(%v) = %d, out of range [0,511]", score, level)
		}
		if level < prev {
			t.Errorf("CurvatureColorLevel(%v) = %d, not monotonically increasing (prev was %d)", score, level, prev)
		}
		prev = level
	}
}

// TestGradientColor verifies the color gradient output.
func TestGradientColor(t *testing.T) {
	tests := []struct {
		level     int
		wantColor string
	}{
		{level: 0, wantColor: TierColors[0]}, // green
		{level: 256, wantColor: "FF0000FF"},  // red (AABBGGRR: A=FF,B=00,G=00,R=FF)
		{level: 511, wantColor: "FFFF00FF"},  // magenta (AABBGGRR: A=FF,B=FF,G=00,R=FF)
	}

	for _, tc := range tests {
		t.Run(fmt.Sprintf("level_%d", tc.level), func(t *testing.T) {
			got := GradientColor(tc.level)
			if got != tc.wantColor {
				t.Errorf("GradientColor(%d) = %q, want %q", tc.level, got, tc.wantColor)
			}
		})
	}

	// Level 1 should be yellow-ish: high green, full red, no blue (AABBGGRR)
	// FF00FFFF would be full yellow (A=FF, B=00, G=FF, R=FF)
	level1 := GradientColor(1)
	if len(level1) != 8 {
		t.Errorf("GradientColor(1) = %q, want 8-char AABBGGRR string", level1)
	}
	// Red channel (last two chars) should be FF
	if level1[6:] != "FF" {
		t.Errorf("GradientColor(1) red channel = %q, want FF", level1[6:])
	}
	// Blue channel (chars 2-3) should be 00
	if level1[2:4] != "00" {
		t.Errorf("GradientColor(1) blue channel = %q, want 00", level1[2:4])
	}
	// Green channel (chars 4-5) should be high (near FF) for level 1
	greenStr := level1[4:6]
	var green int
	if _, err := fmt.Sscanf(greenStr, "%X", &green); err != nil {
		t.Fatalf("GradientColor(1) green channel parse error: %v", err)
	}
	if green < 250 {
		t.Errorf("GradientColor(1) green = %d, want near 255 (yellow)", green)
	}
}

func TestGradientColorCSS(t *testing.T) {
	tests := []struct {
		level int
		want  string
	}{
		{0, "#10e000"},   // level 0 → TierColors[0] KML "F000E010" → CSS #10e000
		{1, "#ffff00"},   // level 1 → yellow: KML "FF00FFFF" → CSS #ffff00
		{256, "#ff0000"}, // level 256 → red: KML "FF0000FF" → CSS #ff0000
		{511, "#ff00ff"}, // level 511 → magenta: KML "FFFF00FF" → CSS #ff00ff
	}
	for _, tc := range tests {
		got := GradientColorCSS(tc.level)
		if got != tc.want {
			t.Errorf("GradientColorCSS(%d) = %q, want %q", tc.level, got, tc.want)
		}
	}
}
