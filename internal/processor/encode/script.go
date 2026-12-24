package encode

import (
	"context"
	"time"

	luajson "github.com/layeh/gopher-json"
	lua "github.com/yuin/gopher-lua"
)

const (
	ScriptTimeout               = 3 * time.Second
	ScriptTypeTelemetryDownlink = "B"
	ScriptTypeAttributeDownlink = "D"
	ScriptTypeCommand           = "E"
	EnableFlagEnabled           = "Y"
)

// Run owns the VM until encoding stops, including after cancellation.
func Run(ctx context.Context, scriptContent string, jsonData []byte) (string, error) {
	execCtx, cancel := context.WithTimeout(ctx, ScriptTimeout)
	defer cancel()
	L := lua.NewState()
	defer L.Close()
	L.SetContext(execCtx)
	SetupSandbox(L)
	data, err := executeEncodeScript(L, scriptContent, jsonData)
	if execCtx.Err() != nil {
		return "", execCtx.Err()
	}
	return data, err
}

// executeEncodeScript 执行编码脚本
func executeEncodeScript(L *lua.LState, scriptContent string, jsonData []byte) (string, error) {
	// 直接执行脚本（DoString 会加载并执行脚本定义的函数）
	if err := L.DoString(scriptContent); err != nil {
		return "", err
	}

	// 调用 encodeInp 函数
	encodeInp := L.GetGlobal("encodeInp")
	if encodeInp.Type() == lua.LTNil {
		return "", &lua.ApiError{
			Type:   lua.ApiErrorRun,
			Object: lua.LString("function 'encodeInp' not found in script"),
		}
	}

	// 调用脚本函数：encodeInp(msg, topic)
	err := L.CallByParam(lua.P{
		Fn:      encodeInp,
		NRet:    1,
		Protect: true,
	}, lua.LString(jsonData), lua.LString(""))

	if err != nil {
		return "", err
	}

	// 获取返回值
	result := L.Get(-1)
	L.Pop(1)

	if result.Type() != lua.LTString {
		return "", &lua.ApiError{
			Type:   lua.ApiErrorRun,
			Object: lua.LString("script must return a string"),
		}
	}

	return result.String(), nil
}

// SetupSandbox 设置 Lua 沙箱环境（禁用危险函数并加载安全模块）
func SetupSandbox(L *lua.LState) {
	// ⚠️ 重要：必须先加载安全模块，再禁用部分功能
	// PreloadModule 需要访问 package.preload 表
	L.PreloadModule("json", luajson.Loader)

	// 兼容旧脚本中的 os.time()，但不开放 os.execute、os.remove 等危险能力。
	originalOS := L.GetGlobal("os")
	safeOS := L.NewTable()
	if osTable, ok := originalOS.(*lua.LTable); ok {
		safeOS.RawSetString("time", osTable.RawGetString("time"))
	}

	// 禁用危险的标准库
	L.SetGlobal("os", safeOS)             // 仅保留安全且向后兼容的 os.time
	L.SetGlobal("io", lua.LNil)           // 禁用 io 库（文件 IO）
	L.SetGlobal("dofile", lua.LNil)       // 禁用 dofile
	L.SetGlobal("loadfile", lua.LNil)     // 禁用 loadfile
	L.SetGlobal("load", lua.LNil)         // 禁用 load
	L.SetGlobal("loadstring", lua.LNil)   // 禁用 loadstring
	L.SetGlobal("rawget", lua.LNil)       // 禁用 rawget（可绕过沙箱）
	L.SetGlobal("rawset", lua.LNil)       // 禁用 rawset（可绕过沙箱）
	L.SetGlobal("setmetatable", lua.LNil) // 禁用 setmetatable（可绕过沙箱）
	L.SetGlobal("getmetatable", lua.LNil) // 禁用 getmetatable（可绕过沙箱）

	// ⚠️ 注意：不能禁用 package 和 require
	// - require 函数是脚本加载预加载模块的唯一方式（如 require("json")）
	// - 虽然保留了 package 和 require，但由于禁用了 io/os/dofile/loadfile，
	//   脚本无法动态加载外部文件，只能使用 PreloadModule 预加载的安全模块

	// 保留安全的基础函数：
	// print, tostring, tonumber, type, pairs, ipairs, next
	// table.*, string.*, math.*
	// require（用于加载预加载的安全模块）
	// package（用于 require 的内部机制）
	// 这些函数默认保留，无需额外设置
}
