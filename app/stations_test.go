package main

import (
	"testing"
)

func TestFlexFloatUnmarshalJSON(t *testing.T) {
	var number FlexFloat
	if err := number.UnmarshalJSON([]byte(`12.34`)); err != nil {
		t.Fatalf("numeric unmarshal failed: %v", err)
	}
	if float64(number) != 12.34 {
		t.Fatalf("expected 12.34, got %v", number)
	}

	var strNum FlexFloat
	if err := strNum.UnmarshalJSON([]byte(`"56.78"`)); err != nil {
		t.Fatalf("string unmarshal failed: %v", err)
	}
	if float64(strNum) != 56.78 {
		t.Fatalf("expected 56.78, got %v", strNum)
	}

	var invalid FlexFloat
	if err := invalid.UnmarshalJSON([]byte(`"not-a-number"`)); err == nil {
		t.Fatal("expected error for invalid string float")
	}

	var wrongType FlexFloat
	if err := wrongType.UnmarshalJSON([]byte(`{"value":1}`)); err == nil {
		t.Fatal("expected error when value is neither number nor string")
	}
}
