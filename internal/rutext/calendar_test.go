package rutext

import (
	"testing"
	"time"
)

func TestCalendar(t *testing.T) {
	if got := MonthGenitive(time.January) + " " + MonthGenitive(time.December); got != "января декабря" {
		t.Fatalf("MonthGenitive: %q", got)
	}
	if got := Weekday(time.Sunday) + " " + Weekday(time.Saturday); got != "воскресенье суббота" {
		t.Fatalf("Weekday: %q", got)
	}
	if got := WeekdayShort(time.Monday) + " " + WeekdayShort(time.Sunday); got != "пн вс" {
		t.Fatalf("WeekdayShort: %q", got)
	}
	if !isMonthGenitive("Ноября") || isMonthGenitive("ноябрь") {
		t.Fatal("isMonthGenitive")
	}
}
