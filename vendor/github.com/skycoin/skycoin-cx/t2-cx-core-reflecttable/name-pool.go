package reflecttable

// NamePool interns names in the order they are first seen.
type NamePool struct {
	NamePoolTexts   []CXReflectionName
	NamePoolNumbers map[CXReflectionName]int32
}

// NamePoolIntern returns the number of text, adding it when new.
func (pool *NamePool) NamePoolIntern(text CXReflectionName) int32 {
	if nameIndex, found := pool.NamePoolNumbers[text]; found {
		return nameIndex
	}
	if pool.NamePoolNumbers == nil {
		pool.NamePoolNumbers = map[CXReflectionName]int32{}
	}
	nameIndex := int32(len(pool.NamePoolTexts))
	pool.NamePoolTexts = append(pool.NamePoolTexts, text)
	pool.NamePoolNumbers[text] = nameIndex
	return nameIndex
}
