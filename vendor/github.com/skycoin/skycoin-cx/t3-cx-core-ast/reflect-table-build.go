package ast

// reflectArrayCount returns how many arrays specs has.
func reflectArrayCount(specs []int) int {
	return gcArrayCount(specs)
}
