package render

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestCheckCaptureArea(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		width, height float64
		wantErr       bool
	}{
		"at the pixel cap":   {width: 8000, height: 5000},
		"over the pixel cap": {width: 8000, height: 5001, wantErr: true},
		"at the edge cap":    {width: maxCaptureEdge, height: 1},
		"over the edge cap":  {width: maxCaptureEdge + 1, height: 1, wantErr: true},
		"nan":                {width: math.NaN(), height: 10, wantErr: true},
		"infinite":           {width: math.Inf(1), height: 10, wantErr: true},
		"negative":           {width: -10, height: 10, wantErr: true},
		"zero":               {width: 0, height: 10, wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkCaptureArea("the area", test.width, test.height)
			if got := err != nil; got != test.wantErr {
				t.Fatalf("checkCaptureArea(%v, %v) = %v, want error %v", test.width, test.height, err, test.wantErr)
			}
			if err != nil && !errors.Is(err, errCaptureTooLarge) {
				t.Fatalf("err = %v, want errCaptureTooLarge", err)
			}
		})
	}
}

func TestResultDetailsSanitizesAndCapsURLs(t *testing.T) {
	t.Parallel()
	longURL := fakePageURL + "?" + strings.Repeat("a", maxURLBytes+64)
	popup := popupReport{url: "http://127.0.0.1:8080/\n" + strings.Repeat("b", maxURLBytes+64)}
	var details struct {
		FinalURL string `json:"final_url"`
		PopupURL string `json:"popup_url"`
	}
	if err := jsonv2.Unmarshal(resultDetails(longURL, popup, "screenshot"), &details); err != nil {
		t.Fatalf("details: %v", err)
	}
	for name, value := range map[string]string{"final_url": details.FinalURL, "popup_url": details.PopupURL} {
		if len(value) > maxURLBytes {
			t.Errorf("%s is %d bytes, limit %d", name, len(value), maxURLBytes)
		}
		if strings.ContainsAny(value, "\n\r\t") {
			t.Errorf("%s carries a control character", name)
		}
	}
}

func TestPopupLineSanitizesAndCapsTheURL(t *testing.T) {
	t.Parallel()
	line := popupLine(popupReport{url: "http://127.0.0.1:8080/\n" + strings.Repeat("c", maxURLBytes+64)})
	if len(line) > len("popup: ")+maxURLBytes+len(" (opened, not followed)") {
		t.Errorf("popup line is %d bytes", len(line))
	}
	if strings.ContainsAny(line, "\n\r\t") {
		t.Errorf("popup line carries a control character: %q", line)
	}
}
