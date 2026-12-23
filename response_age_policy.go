package main

import "time"

// Compare whole-second observations without multiplying untrusted integers or
// losing subsecond budget precision. Saturation means only a lower bound is
// known, so it cannot prove compliance with even a very large age budget.
func responseAgeWithinBudget(age *int64, budget time.Duration) bool {
	if budget <= 0 {
		return true
	}
	return age != nil && *age >= 0 && *age < responseAgeLimit &&
		*age <= int64(budget/time.Second)
}
