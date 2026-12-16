package tum

import "time"

func GetCurrentSemester() (year int, term string) {
	var curTerm string
	var curYear int
	if time.Now().Month() >= 4 && time.Now().Month() < 10 {
		curTerm = "S"
		curYear = time.Now().Year()
	} else {
		curTerm = "W"
		if time.Now().Month() >= 10 {
			curYear = time.Now().Year()
		} else {
			curYear = time.Now().Year() - 1
		}
	}

	return curYear, curTerm
}
