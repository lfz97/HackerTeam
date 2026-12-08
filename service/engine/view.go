package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"HackerTeam/service/engine/tools/functions"

	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

// maxViewDeliveries 限制单轮通过 steer 投递的图片消息上限，防止模型无限循环看图。
const maxViewDeliveries = 8

// ViewMarkerPrefix 标识引擎通过 steer 注入的看图 user 消息前缀，UI 日志与记忆检索须跳过。
const ViewMarkerPrefix = "[view] attached "

func IsViewMarker(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), ViewMarkerPrefix)
}

// viewSteerAfterTool 在 view_image 工具返回后读取临时压缩图并通过 steer 排入当前 run。
func viewSteerAfterTool(enqueue func(model.Message) error) tool.AfterToolCallbackStructured {
	return func(_ context.Context, args *tool.AfterToolArgs) (*tool.AfterToolResult, error) {
		if args == nil || args.ToolName != functionTools.ViewImageToolName {
			return nil, nil
		}
		img, ok := functionTools.ParseViewImageResult(args.Result)
		if !ok {
			return nil, nil
		}
		data, err := os.ReadFile(img.File)
		os.Remove(img.File) // 读取后立即删除临时压缩文件
		if err != nil {
			return &tool.AfterToolResult{CustomResult: functionTools.ViewImageUndelivered(err)}, nil
		}
		msg := model.NewUserMessage(ViewMarkerPrefix + "1 image")
		msg.AddImageData(data, "auto", img.Format)
		if err := enqueue(msg); err != nil {
			return &tool.AfterToolResult{CustomResult: functionTools.ViewImageUndelivered(err)}, nil
		}
		return nil, nil
	}
}

// viewSteer 按 requestID 统计单轮图片 steer 投递次数（重试沿用同 ID 故不重置）。
type viewSteer struct {
	mu        sync.Mutex
	requestID string
	delivered int
}

// take 扣减本轮图片投递名额，requestID 变更时重置计数。
func (v *viewSteer) take(requestID string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.requestID != requestID {
		v.requestID = requestID
		v.delivered = 0
	}
	if v.delivered >= maxViewDeliveries {
		return false
	}
	v.delivered++
	return true
}

// refund 在投递失败时退回名额。
func (v *viewSteer) refund() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.delivered > 0 {
		v.delivered--
	}
}

// enqueueViewImage 将图片 user 消息排入当前活跃 run 的 steer 队列。
func (e *Engine) enqueueViewImage(message model.Message) error {
	requestID := e.curRequestIDSnapshot()
	if requestID == "" {
		return errors.New("no active run to steer")
	}
	if (*e).AgentRunner_p == nil {
		return errors.New("runner is not ready")
	}
	if !e.view.take(requestID) {
		return fmt.Errorf("too many image deliveries in this turn (max %d)", maxViewDeliveries)
	}
	if err := runner.EnqueueUserMessage(
		(*e).AgentRunner_p.Runner,
		requestID,
		message,
	); err != nil {
		e.view.refund()
		return err
	}
	return nil
}
