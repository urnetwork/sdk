// Sorts with slices.SortFunc and SortStableFunc and prints, for each run, the result and a sum of every comparison that was
// asked for, in order. Built with and without packwasm's overlay it prints the same (overlay_test.go).
package main

import (
	"cmp"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
)

// Many elements have one key, and the tag tells them apart.
type element struct {
	key int
	tag int
}

// The same in a larger type of another shape, with pointers in it.
type wideElement struct {
	name  string
	tag   int
	notes [3]string
}

var counts = []int{0, 1, 2, 3, 5, 11, 12, 13, 20, 49, 50, 51, 100, 257, 1000, 3000}

// The order of the keys before the sort, by its name.
var patterns = map[string]func(index int, count int) int{
	"equal":    func(index int, count int) int { return 7 },
	"rising":   func(index int, count int) int { return index },
	"falling":  func(index int, count int) int { return count - index },
	"few":      func(index int, count int) int { return index * 7919 % 5 },
	"mixed":    func(index int, count int) int { return index * 7919 % 1009 },
	"pipe":     func(index int, count int) int { return min(index, count-index) },
	"stairs":   func(index int, count int) int { return index / 10 },
	"last low": func(index int, count int) int { return (index + 1) % count },
}

// What a compare function answers for two keys at its call, by its name. All but the first break the rules of a sort.
var answers = map[string]func(a int, b int, call int) int{
	"honest": func(a int, b int, call int) int { return cmp.Compare(a, b) },
	"large":  func(a int, b int, call int) int { return (a - b) * 1000 },
	"always": func(a int, b int, call int) int { return -1 },
	"never":  func(a int, b int, call int) int { return 1 },
	"same":   func(a int, b int, call int) int { return 0 },
	"turns":  func(a int, b int, call int) int { return call*call%3 - 1 },
	"lies": func(a int, b int, call int) int {
		if call%7 == 3 {
			return cmp.Compare(b, a)
		}
		return cmp.Compare(a, b)
	},
	"panics": func(a int, b int, call int) int {
		if call == 40 {
			panic("the compare function stops")
		}
		return cmp.Compare(a, b)
	},
}

func names[V any](values map[string]V) []string {
	keys := []string{}
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Sorts and writes what was compared: every call's two tags.
func run[E any](values []E, stable bool, key func(E) int, tag func(E) int, answer func(int, int, int) int) string {
	compared := fnv.New64a()
	call := 0
	compare := func(a E, b E) int {
		call += 1
		fmt.Fprintln(compared, tag(a), tag(b))
		return answer(key(a), key(b), call)
	}
	stopped := any(nil)
	func() {
		defer func() { stopped = recover() }()
		if stable {
			slices.SortStableFunc(values, compare)
		} else {
			slices.SortFunc(values, compare)
		}
	}()
	order := fnv.New64a()
	for _, value := range values {
		fmt.Fprintln(order, key(value), tag(value))
	}
	return fmt.Sprintf("%d calls %x, order %x, %v", call, compared.Sum64(), order.Sum64(), stopped)
}

func main() {
	for _, count := range counts {
		for _, pattern := range names(patterns) {
			for _, answer := range names(answers) {
				for _, stable := range []bool{false, true} {
					values, wideValues := []element{}, []wideElement{}
					for index := range count {
						key := patterns[pattern](index, count)
						values = append(values, element{key: key, tag: index})
						wideValues = append(wideValues, wideElement{name: strings.Repeat("k", key%50), tag: index})
					}
					fmt.Println(count, pattern, answer, stable,
						run(values, stable, func(e element) int { return e.key }, func(e element) int { return e.tag }, answers[answer]),
						run(wideValues, stable, func(e wideElement) int { return len(e.name) }, func(e wideElement) int { return e.tag }, answers[answer]))
				}
			}
		}
	}
}
