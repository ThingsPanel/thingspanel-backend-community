package processor

import (
	"context"

	lua "github.com/yuin/gopher-lua"
	"project/internal/processor/encode"
)

// LuaExecutor Lua 脚本执行器
type LuaExecutor struct {
}

// NewLuaExecutor 创建 Lua 执行器
func NewLuaExecutor() *LuaExecutor {
	return &LuaExecutor{}
}

// ExecuteDecode 执行解码脚本（上行：设备原始数据 -> JSON）
// scriptContent: 脚本内容
// rawData: 原始字节数据
func (e *LuaExecutor) ExecuteDecode(ctx context.Context, scriptContent string, rawData []byte) (string, error) {
	// 创建带超时的上下文
	execCtx, cancel := context.WithTimeout(ctx, ScriptTimeout)
	defer cancel()

	// 创建独立的 Lua 虚拟机
	L := lua.NewState()
	defer L.Close()

	// 设置沙箱环境和加载必要的模块（必须在启动 goroutine 之前完成）
	encode.SetupSandbox(L)

	// 在协程中执行脚本（支持超时控制）
	resultChan := make(chan string, 1)
	errChan := make(chan error, 1)

	go func() {
		result, err := e.executeDecodeScript(L, scriptContent, rawData)
		if err != nil {
			errChan <- err
			return
		}
		resultChan <- result
	}()

	// 等待执行完成或超时
	select {
	case <-execCtx.Done():
		L.Close() // 强制关闭 Lua 虚拟机
		return "", NewScriptTimeoutError()
	case err := <-errChan:
		return "", NewScriptExecuteError(err)
	case result := <-resultChan:
		return result, nil
	}
}

// ExecuteEncode 执行编码脚本（下行：JSON -> 设备协议数据）
// scriptContent: 脚本内容
// jsonData: JSON 格式的标准化数据
func (e *LuaExecutor) ExecuteEncode(ctx context.Context, scriptContent string, jsonData []byte) (string, error) {
	data, err := encode.Run(ctx, scriptContent, jsonData)
	if err == context.Canceled || err == context.DeadlineExceeded {
		return "", NewScriptTimeoutError()
	}
	if err != nil {
		return "", NewScriptExecuteError(err)
	}
	return data, nil
}

// executeDecodeScript 执行解码脚本
func (e *LuaExecutor) executeDecodeScript(L *lua.LState, scriptContent string, rawData []byte) (string, error) {
	// 直接执行脚本（DoString 会加载并执行脚本定义的函数）
	if err := L.DoString(scriptContent); err != nil {
		return "", err
	}

	// 调用 encodeInp 函数（兼容现有脚本）
	// 注意：这里函数名保持 encodeInp 是为了兼容现有脚本
	encodeInp := L.GetGlobal("encodeInp")
	if encodeInp.Type() == lua.LTNil {
		return "", &lua.ApiError{
			Type:   lua.ApiErrorRun,
			Object: lua.LString("function 'encodeInp' not found in script"),
		}
	}

	// 调用脚本函数：encodeInp(msg, topic)
	// 新的设计中不使用 topic，传空字符串
	err := L.CallByParam(lua.P{
		Fn:      encodeInp,
		NRet:    1,
		Protect: true,
	}, lua.LString(rawData), lua.LString(""))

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
