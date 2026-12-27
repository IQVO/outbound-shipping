package palletplan

import "slices"

// segregated is the DOT class-level segregation table (49 CFR 177.848,
// collapsed to the nine parent classes), the same matrix fulfillment-execution
// applies to one carton. Bounded contexts share no code, so it is restated.
// segregated[a] lists the classes that may not share a pallet with class a:
// class 1 goes with nothing, itself included.
var segregated = map[int][]int{
	1: {1, 2, 3, 4, 5, 6, 7, 8, 9},
	2: {1, 3, 4, 5, 6, 7, 8},
	3: {1, 2, 5, 6},
	4: {1, 2, 6, 8},
	5: {1, 2, 3, 6, 8},
	6: {1, 2, 3, 4, 5, 8},
	7: {1, 2},
	8: {1, 2, 4, 5, 6},
	9: {1},
}

// incompatible reports whether two hazard classes may not share a pallet; 0
// (no class) is compatible with everything.
func incompatible(a, b int) bool {
	if b == 0 {
		return false
	}
	return slices.Contains(segregated[a], b)
}
