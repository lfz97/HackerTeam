package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/session"
)

// ListResumeItems 返回当前工作目录下可恢复会话列表的 JSON。
func (e *Engine) ListResumeItems() string {
	items, err := e.listResumeItems()
	if err != nil {
		(*e).appendTyped(RecError, "failed to read session list: "+err.Error())
		return "[]"
	}
	if len(items) == 0 {
		(*e).setNotice(NoticeWarning, "no previous sessions in this directory")
		return "[]"
	}
	b, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// CheckoutSession 切换到指定会话，运行中拒绝切换。
func (e *Engine) CheckoutSession(id string) error {
	if e.isRunning() {
		(*e).setNotice(NoticeWarning, "agent is running, try /resume later")
		return fmt.Errorf("conversation in progress")
	}
	if err := e.switchSession(id); err != nil {
		(*e).appendTyped(RecError, "failed to restore session: "+err.Error())
		return err
	}
	(*e).setNotice(NoticeSuccess, "resumed session "+shortID(id))
	return nil
}

// listResumeItems 查询当前用户全部会话并按更新时间倒序排列。
func (e *Engine) listResumeItems() ([]ResumeItem, error) {
	sessions, err := (*e).SessionService_p.ListSessions(
		context.Background(),
		session.UserKey{AppName: (*e).Agentname, UserID: e.config.snapshot().User.UserID},
	)
	if err != nil {
		return nil, err
	}
	cur := (*e).SessionId
	type entry struct {
		item      ResumeItem
		updatedAt time.Time
	}
	entries := make([]entry, 0, len(sessions))
	for _, s := range sessions {
		entries = append(entries, entry{
			item: ResumeItem{
				ID:        s.ID,
				Title:     firstUserText(s),
				UpdatedAt: s.UpdatedAt.Local().Format("01-02 15:04"),
				Current:   s.ID == cur,
			},
			updatedAt: s.UpdatedAt,
		})
	}
	// 按原始 UpdatedAt 排序，避免跨年时 MM-DD 字符串字典序错乱
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].updatedAt.After(entries[j].updatedAt)
	})
	items := make([]ResumeItem, len(entries))
	for i, en := range entries {
		items[i] = en.item
	}
	return items, nil
}

// firstUserText 提取会话首条非空用户文本作为恢复列表标题。
func firstUserText(s *session.Session) string {
	for i := range s.Events {
		ev := &s.Events[i]
		if ev.Author != "user" || ev.Response == nil {
			continue
		}
		for _, ch := range ev.Response.Choices {
			text := ch.Message.Content
			if text == "" {
				text = ch.Delta.Content
			}
			text = strings.TrimSpace(text)
			if text == "" {
				continue
			}
			text = strings.ReplaceAll(text, "\n", " ")
			if runes := []rune(text); len(runes) > 40 {
				text = string(runes[:40]) + "…"
			}
			return text
		}
	}
	return "(no text message)"
}

// switchSession 切换当前 SessionId 并重放历史事件到消息日志。
func (e *Engine) switchSession(id string) error {
	sess, err := (*e).SessionService_p.GetSession(
		context.Background(),
		session.Key{AppName: (*e).Agentname, UserID: e.config.snapshot().User.UserID, SessionID: id},
	)
	if err != nil {
		return err
	}
	if sess == nil {
		return fmt.Errorf("session %s does not exist", id)
	}
	(*e).SessionId = id
	(*e).RequestId = uuid.New().String()
	(*e).clearRecords()
	for i := range sess.Events {
		e.replayEvent(&sess.Events[i])
	}
	return nil
}

// replayEvent 将持久化事件重放为前端消息日志记录。
func (e *Engine) replayEvent(ev *event.Event) {
	if ev.Response == nil {
		return
	}
	if ev.Author == "user" {
		for _, ch := range ev.Response.Choices {
			msg := ch.Message
			if msg.Content == "" {
				msg.Content = ch.Delta.Content
			}
			// 与 emitChoice 共享隐藏规则，避免恢复会话时回显引擎注入的看图标记消息
			if isHiddenUserRecord(msg) {
				return
			}
			if strings.TrimSpace(msg.Content) != "" {
				(*e).appendTyped(RecUser, msg.Content)
				return
			}
		}
		return
	}
	for _, ch := range ev.Response.Choices {
		m := ch.Message
		if strings.TrimSpace(m.Content) == "" && len(m.ToolCalls) == 0 && m.Role != "tool" {
			continue
		}
		e.AppendRecordJSON(wireMsg(RecMessage, m))
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
