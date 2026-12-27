package ffprobe

import "testing"

func TestBitDepthIsReadFromThePixelFormat(t *testing.T) {
	for pixels, want := range map[string]int{
		"": 0, "yuv420p": 8, "yuvj420p": 8, "nv12": 8,
		"yuv420p10le": 10, "p010le": 10, "yuv444p12be": 12, "yuv420p9le": 9,
	} {
		if got := bitDepth(pixels); got != want {
			t.Errorf("bitDepth(%q) = %d, want %d", pixels, got, want)
		}
	}
}

func TestFrameRateIsReadFromAFraction(t *testing.T) {
	for value, want := range map[string]float64{
		"24000/1001": 23.976, "25/1": 25, "0/0": 0, "": 0, "30": 0,
	} {
		if got := frameRate(value); got != want {
			t.Errorf("frameRate(%q) = %v, want %v", value, got, want)
		}
	}
}
