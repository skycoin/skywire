package compileropcodes

// astPackage is a package of an astSlot with its names in the store.
type astPackage struct {
	astPackageName      int64
	astPackageFunctions []int32
	astPackageStructs   []int32
	astPackageGlobals   []int64
}
