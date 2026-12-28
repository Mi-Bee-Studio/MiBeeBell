package api

import "github.com/Mi-Bee-Studio/MiBeeBell/internal/muteinterval"

// muteintervalValidate is a thin alias so handler code reads cleanly and
// tests can stub nothing.
func muteintervalValidate(cronExpr, tz string, exceptions []string) error {
	return muteinterval.Validate(cronExpr, tz, exceptions)
}
