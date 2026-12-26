//go:build !tinygo

// Package wasm pkg/router/policy/wasm/host.go c2-net-routing
//
// Host functions of the "skywire" module for WASM guests, mirroring the Starlark stdlib.
// Arguments and results are (offset, length) pairs in guest memory.
package wasm

import (
	"context"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/skycoin/skywire/pkg/router/policy"
)

// hostEnv is the per-instance state of the host functions, the Provider and a logger.
type hostEnv struct {
	provider policy.Provider
	logger   func(format string, args ...any)
	source   string
}

// readString reads a string from guest memory, bounds-checked.
func readString(mem api.Memory, offset, length uint32) string {
	buf, ok := mem.Read(offset, length)
	if !ok {
		return ""
	}
	return string(buf)
}

// writeOutput copies data into a guest buffer from its alloc export and returns
// offset | length << 32.
func writeOutput(ctx context.Context, mod api.Module, data []byte) uint64 {
	if len(data) == 0 {
		return 0
	}
	alloc := mod.ExportedFunction("alloc")
	if alloc == nil {
		return 0
	}
	res, err := alloc.Call(ctx, uint64(len(data)))
	if err != nil || len(res) == 0 {
		return 0
	}
	offset, ok := wasmPtr(res[0])
	if !ok {
		return 0
	}
	if ok := mod.Memory().Write(offset, data); !ok {
		return 0
	}
	return uint64(offset) | (uint64(len(data)) << 32)
}

// installHostFunctions registers the stdlib host functions, using the raw GoModuleFunc form
// so packed uint64 returns are accepted.
func installHostFunctions(_ context.Context, env *hostEnv, builder wazero.HostModuleBuilder) {
	twoU32 := []api.ValueType{api.ValueTypeI32, api.ValueTypeI32}
	oneU64 := []api.ValueType{api.ValueTypeI64}

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, mod api.Module, stack []uint64) {
			pkOff := api.DecodeU32(stack[0])
			pkLen := api.DecodeU32(stack[1])
			pk := readString(mod.Memory(), pkOff, pkLen)
			cc := "??"
			if env.provider != nil {
				cc = env.provider.Geo(pk)
			}
			stack[0] = writeOutput(ctx, mod, []byte(cc))
		}), twoU32, oneU64).
		Export("geo_country")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
			pkOff := api.DecodeU32(stack[0])
			pkLen := api.DecodeU32(stack[1])
			pk := readString(mod.Memory(), pkOff, pkLen)
			ms := int64(0)
			if env.provider != nil {
				ms = int64(env.provider.Latency(pk))
			}
			stack[0] = uint64(ms) //nolint:gosec
		}), twoU32, oneU64).
		Export("transports_latency")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(ctx context.Context, mod api.Module, stack []uint64) {
			pkOff := api.DecodeU32(stack[0])
			pkLen := api.DecodeU32(stack[1])
			pk := readString(mod.Memory(), pkOff, pkLen)
			kind := ""
			if env.provider != nil {
				kind = env.provider.Kind(pk)
			}
			stack[0] = writeOutput(ctx, mod, []byte(kind))
		}), twoU32, oneU64).
		Export("transports_kind")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
			pkOff := api.DecodeU32(stack[0])
			pkLen := api.DecodeU32(stack[1])
			pk := readString(mod.Memory(), pkOff, pkLen)
			b := uint64(0)
			if env.provider != nil && env.provider.Trusted(pk) {
				b = 1
			}
			stack[0] = b
		}), twoU32, oneU64).
		Export("peers_is_trusted")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
			pkOff := api.DecodeU32(stack[0])
			pkLen := api.DecodeU32(stack[1])
			pk := readString(mod.Memory(), pkOff, pkLen)
			b := uint64(0)
			if env.provider != nil && env.provider.Hypervisor(pk) {
				b = 1
			}
			stack[0] = b
		}), twoU32, oneU64).
		Export("peers_is_hypervisor")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
			off := api.DecodeU32(stack[0])
			ln := api.DecodeU32(stack[1])
			msg := readString(mod.Memory(), off, ln)
			env.logger("policy %s: info: %s", env.source, msg)
		}), twoU32, nil).
		Export("log_info")

	builder.NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(_ context.Context, mod api.Module, stack []uint64) {
			off := api.DecodeU32(stack[0])
			ln := api.DecodeU32(stack[1])
			msg := readString(mod.Memory(), off, ln)
			env.logger("policy %s: warn: %s", env.source, msg)
		}), twoU32, nil).
		Export("log_warn")
}

// packPtrLen packs offset (low 32 bits) and length (high 32 bits) into a uint64.
func packPtrLen(offset, length uint32) uint64 {
	return uint64(offset) | (uint64(length) << 32)
}

// unpackPtrLen reverses packPtrLen.
func unpackPtrLen(packed uint64) (offset, length uint32) {
	return uint32(packed & 0xFFFFFFFF), uint32(packed >> 32)
}

var _ = packPtrLen
