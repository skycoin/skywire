package gostd

import (
	"fmt"
	"reflect"
	"strings"
)

// ObjectReferenceTypeMismatch is the runtime error of a reference passed
// where a function takes an object of another type. MismatchExpected is a
// nil pointer of the type the function takes, such as (*strings.Builder)(nil),
// or a nil pointer to the interface it takes, such as (*hash.Hash32)(nil).
type ObjectReferenceTypeMismatch struct {
	MismatchReference int32
	MismatchExpected  any
}

func (fault ObjectReferenceTypeMismatch) Error() string {
	expectedType := reflect.TypeOf(fault.MismatchExpected)
	if expectedType.Kind() == reflect.Pointer && expectedType.Elem().Kind() == reflect.Interface {
		expectedType = expectedType.Elem()
	}
	article := "a"
	if strings.ContainsRune("aeiou", rune(expectedType.String()[0])) {
		article = "an"
	}
	return fmt.Sprintf("Go object reference %d is not %s %s", fault.MismatchReference, article, expectedType)
}
