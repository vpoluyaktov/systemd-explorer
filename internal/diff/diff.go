// Package diff compares two small texts line by line.
package diff

import "strings"

const context = 3

// Lines returns a unified-style diff: each line starts with ' ', '-' or '+',
// and "..." stands for unchanged lines left out. Equal texts give nil.
func Lines(before, after string) []string {
	a, b := split(before), split(after)
	// common[i][j] is the length of the longest common run of a[i:] and b[j:].
	common := make([][]int, len(a)+1)
	for i := range common {
		common[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var all []string
	changed := false
	for i, j := 0, 0; i < len(a) || j < len(b); {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			all = append(all, " "+a[i])
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || common[i+1][j] >= common[i][j+1]):
			all, changed = append(all, "-"+a[i]), true
			i++
		default:
			all, changed = append(all, "+"+b[j]), true
			j++
		}
	}
	if !changed {
		return nil
	}
	return trim(all)
}

// trim keeps only lines near a change.
func trim(all []string) []string {
	keep := make([]bool, len(all))
	for i, l := range all {
		if l[0] != ' ' {
			for j := max(0, i-context); j <= min(len(all)-1, i+context); j++ {
				keep[j] = true
			}
		}
	}
	var out []string
	for i, l := range all {
		if keep[i] {
			out = append(out, l)
		} else if i == 0 || keep[i-1] {
			out = append(out, "...")
		}
	}
	return out
}

func split(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
