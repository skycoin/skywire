skyobject
=========

Skyobject represents the tree of CX objects under a root object. It keeps the
objects in a [CXDS](../data/cxds/README.md) and the roots in an
[IdxDB](../data/idxdb/README.md).

## Types

A schema can use these types, and types that are made of them:

- `int8`, `int16`, `int32`, `int64`
- `uint8`, `uint16`, `uint32`, `uint64`
- `float32`, `float64`
- `string`
- arrays and slices of them
- structures that contain only them

A structure can also have fields that CXO does not store.
