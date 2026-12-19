package valuetypes

type Type struct {
	typeName  CXTypeName
	sizeBytes Pointer
	primitive bool
}
