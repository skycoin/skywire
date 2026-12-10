package agenttrace

import (
	"strconv"
	"strings"
)

// deltaContext is the number of unchanged lines a hunk keeps around a
// change.
const deltaContext = 3

// deltaCellLimit bounds the table of the line diff. Past it the delta
// removes every old line and adds every new one.
const deltaCellLimit = 4 << 20

// Delta returns the line diff from before to after in the unified format,
// without the --- and +++ header: hunks starting with @@, then lines
// starting with a space, - or +. A last line without a newline is marked
// as diff marks it. It is empty when the two are equal.
func Delta(before, after string) string {
	if before == after {
		return ""
	}
	oldLines, newLines := deltaLines(before), deltaLines(after)
	operations := deltaOperations(oldLines, newLines)

	var builder strings.Builder
	for start := 0; start < len(operations); {
		for start < len(operations) && operations[start].kind == ' ' {
			start++
		}
		if start == len(operations) {
			break
		}
		first := max(0, start-deltaContext)
		end, quiet := start, 0
		for end < len(operations) && quiet <= 2*deltaContext {
			if operations[end].kind == ' ' {
				quiet++
			} else {
				quiet = 0
			}
			end++
		}
		end -= max(0, quiet-deltaContext)
		oldStart, newStart, oldCount, newCount := operations[first].oldLine, operations[first].newLine, 0, 0
		for _, operation := range operations[first:end] {
			if operation.kind != '+' {
				oldCount++
			}
			if operation.kind != '-' {
				newCount++
			}
		}
		builder.WriteString("@@ -" + deltaRange(oldStart, oldCount) + " +" + deltaRange(newStart, newCount) + " @@\n")
		for _, operation := range operations[first:end] {
			builder.WriteByte(operation.kind)
			builder.WriteString(operation.text)
			if !strings.HasSuffix(operation.text, "\n") {
				builder.WriteString("\n\\ No newline at end of file\n")
			}
		}
		start = end
	}
	return builder.String()
}

type deltaOperation struct {
	kind             byte
	text             string
	oldLine, newLine int
}

// deltaLines splits text into lines that keep their newline.
func deltaLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// deltaOperations is the edit script of a longest common subsequence of
// the lines, with the 1-based line each operation is at in either text.
func deltaOperations(oldLines, newLines []string) []deltaOperation {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix && oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	oldMiddle, newMiddle := oldLines[prefix:len(oldLines)-suffix], newLines[prefix:len(newLines)-suffix]

	var operations []deltaOperation
	oldLine, newLine := 1, 1
	keep := func(text string) {
		operations = append(operations, deltaOperation{' ', text, oldLine, newLine})
		oldLine++
		newLine++
	}
	remove := func(text string) {
		operations = append(operations, deltaOperation{'-', text, oldLine, newLine})
		oldLine++
	}
	add := func(text string) {
		operations = append(operations, deltaOperation{'+', text, oldLine, newLine})
		newLine++
	}
	for _, text := range oldLines[:prefix] {
		keep(text)
	}
	rows, columns := len(oldMiddle), len(newMiddle)
	if (rows+1)*(columns+1) > deltaCellLimit {
		for _, text := range oldMiddle {
			remove(text)
		}
		for _, text := range newMiddle {
			add(text)
		}
	} else {
		// common[i][j] is the length of a longest common subsequence of
		// oldMiddle[i:] and newMiddle[j:].
		common := make([][]int32, rows+1)
		for i := range common {
			common[i] = make([]int32, columns+1)
		}
		for i := rows - 1; i >= 0; i-- {
			for j := columns - 1; j >= 0; j-- {
				if oldMiddle[i] == newMiddle[j] {
					common[i][j] = common[i+1][j+1] + 1
				} else {
					common[i][j] = max(common[i+1][j], common[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < rows || j < columns {
			switch {
			case i < rows && j < columns && oldMiddle[i] == newMiddle[j]:
				keep(oldMiddle[i])
				i++
				j++
			case i < rows && (j == columns || common[i+1][j] >= common[i][j+1]):
				remove(oldMiddle[i])
				i++
			default:
				add(newMiddle[j])
				j++
			}
		}
	}
	for _, text := range oldLines[len(oldLines)-suffix:] {
		keep(text)
	}
	return operations
}

// deltaRange is the start,count of a hunk header, where a count of 1 is
// left out and an empty range starts at the line before it.
func deltaRange(start, count int) string {
	switch count {
	case 0:
		return strconv.Itoa(start-1) + ",0"
	case 1:
		return strconv.Itoa(start)
	}
	return strconv.Itoa(start) + "," + strconv.Itoa(count)
}
