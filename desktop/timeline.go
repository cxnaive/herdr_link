package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
)

const chatContentWidth = 1080
const chatGutter = 24

type timelineTool struct {
	key   string
	value map[string]any
}
type renderedText struct{ source, rendered string }

func (c *conversation) markdownText(id, src string) string {
	if c.markdownCache == nil || len(c.markdownCache) > 2200 {
		c.markdownCache = map[string]renderedText{}
	}
	if previous, ok := c.markdownCache[id]; ok && previous.source == src {
		return previous.rendered
	}
	value := citationMarkdown(src)
	c.markdownCache[id] = renderedText{src, value}
	return value
}

type timelineBlock struct {
	key           string
	message       *entry
	messageImages []imageReference
	tools         []timelineTool
	images        []imageReference
}

type entrySignature struct {
	id, role, text string
	tools, images  int
	firstTool      *map[string]any
	lastTool       *map[string]any
}

func signatureFor(e *entry) entrySignature {
	sig := entrySignature{
		id:     e.ID,
		role:   e.Role,
		text:   e.Text,
		tools:  len(e.Tools),
		images: len(e.Images),
	}
	if n := len(e.Tools); n > 0 {
		sig.firstTool = &e.Tools[0]
		sig.lastTool = &e.Tools[n-1]
	}
	return sig
}

func (c *conversation) blocksMatch(entries []entry) bool {
	if c.blocksCache == nil || len(c.blocksSig) != len(entries) {
		return false
	}
	for i := range entries {
		e := &entries[i]
		s := c.blocksSig[i]
		if e.ID != s.id || e.Role != s.role || e.Text != s.text || len(e.Tools) != s.tools || len(e.Images) != s.images {
			return false
		}
		if len(e.Tools) > 0 && (&e.Tools[0] != s.firstTool || &e.Tools[len(e.Tools)-1] != s.lastTool) {
			return false
		}
	}
	return true
}

func (c *conversation) cachedBlocks() []timelineBlock {
	if c.blocksMatch(c.entries) {
		return c.blocksCache
	}
	c.blocksCache = conversationBlocks(c.entries)
	if cap(c.blocksSig) < len(c.entries) {
		c.blocksSig = make([]entrySignature, len(c.entries))
	} else {
		c.blocksSig = c.blocksSig[:len(c.entries)]
	}
	for i := range c.entries {
		c.blocksSig[i] = signatureFor(&c.entries[i])
	}
	c.blocksGen++
	c.searchCacheBlocks = nil
	c.searchCacheQuery = ""
	if len(c.toolValueCache) > 0 {
		clear(c.toolValueCache)
	}
	return c.blocksCache
}

func (c *conversation) cachedToolValue(toolKey, field string, v any) string {
	cacheKey := toolKey + "\x00" + field
	if c.toolValueCache != nil {
		if value, ok := c.toolValueCache[cacheKey]; ok {
			return value
		}
	}
	value := toolValue(v)
	if c.toolValueCache == nil || len(c.toolValueCache) > 4096 {
		c.toolValueCache = map[string]string{}
	}
	c.toolValueCache[cacheKey] = value
	return value
}

func (c *conversation) filteredBlocks(blocks []timelineBlock, query string) []timelineBlock {
	if query == "" {
		return blocks
	}
	if c.searchCacheGen == c.blocksGen && c.searchCacheQuery == query && c.searchCacheBlocks != nil {
		return c.searchCacheBlocks
	}
	filtered := make([]timelineBlock, 0, len(blocks))
	for _, block := range blocks {
		matched := false
		if block.message != nil && strings.Contains(strings.ToLower(block.message.Text), query) {
			matched = true
		}
		if !matched {
			for _, tool := range block.tools {
				if strings.Contains(strings.ToLower(c.cachedToolValue(tool.key, "*", tool.value)), query) {
					matched = true
					break
				}
			}
		}
		if matched {
			filtered = append(filtered, block)
		}
	}
	c.searchCacheGen = c.blocksGen
	c.searchCacheQuery = query
	c.searchCacheBlocks = filtered
	return filtered
}

func conversationBlocks(entries []entry) []timelineBlock {
	blocks := []timelineBlock{}
	pending := timelineBlock{}
	flush := func() {
		if len(pending.tools) > 0 {
			blocks = append(blocks, pending)
			pending = timelineBlock{}
		}
	}
	for i := range entries {
		e := &entries[i]
		boundary := e.Role == "user" || strings.TrimSpace(e.Text) != "" || len(e.Tools) == 0
		if boundary {
			flush()
			if e.Text != "" || len(e.Images) > 0 || e.Role == "user" {
				blocks = append(blocks, timelineBlock{
					key:           "message:" + e.ID,
					message:       e,
					messageImages: entryImages(*e, false),
				})
			}
		}
		for j, tool := range e.Tools {
			id, _ := tool["id"].(string)
			if id == "" {
				id = fmt.Sprint(j)
			}
			key := e.ID + ":tool:" + id
			if pending.key == "" {
				pending.key = "tools:" + key
			}
			pending.tools = append(pending.tools, timelineTool{key, tool})
		}
		if len(e.Tools) > 0 {
			pending.images = append(pending.images, entryImages(*e, true)...)
		}
	}
	flush()
	return blocks
}
func toolValue(v any) string {
	if s, ok := v.(string); ok {
		var parsed any
		if json.Unmarshal([]byte(s), &parsed) == nil {
			b, _ := json.MarshalIndent(parsed, "", "  ")
			return string(b)
		}
		return s
	}
	if v == nil {
		return ""
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
func toolSummaryInline(tool timelineTool) string {
	name, _ := tool.value["name"].(string)
	if name == "" {
		name = "工具"
	}
	hint := ""
	switch raw := tool.value["input"].(type) {
	case string:
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "{") {
			var parsed map[string]any
			if json.Unmarshal([]byte(trimmed), &parsed) == nil {
				for _, key := range []string{"path", "file", "file_path", "cmd", "command", "query", "pattern"} {
					if v, ok := parsed[key].(string); ok && strings.TrimSpace(v) != "" {
						hint = strings.TrimSpace(v)
						break
					}
				}
			}
		} else {
			hint = trimmed
		}
	case map[string]any:
		for _, key := range []string{"path", "file", "file_path", "cmd", "command", "query", "pattern"} {
			if v, ok := raw[key].(string); ok && strings.TrimSpace(v) != "" {
				hint = strings.TrimSpace(v)
				break
			}
		}
	}
	if i := strings.IndexByte(hint, '\n'); i >= 0 {
		hint = hint[:i]
	}
	if len([]rune(hint)) > 48 {
		hint = string([]rune(hint)[:48]) + "…"
	}
	if hint != "" {
		return name + " · " + hint
	}
	return name
}

func toolGroupSummary(tools []timelineTool) string {
	parts := make([]string, 0, min(len(tools), 3))
	for i := 0; i < len(tools) && i < 3; i++ {
		if i == 0 && len(tools) == 1 {
			parts = append(parts, toolSummaryInline(tools[0]))
		} else {
			name, _ := tools[i].value["name"].(string)
			if name == "" {
				name = "工具"
			}
			parts = append(parts, name)
		}
	}
	if len(tools) > 3 {
		parts = append(parts, fmt.Sprintf("+%d", len(tools)-3))
	}
	return strings.Join(parts, " · ")
}

func (a *application) timelineView(c *ui.Context, m *machine, chat *conversation) {
	a.configureChatMarkdown(m, chat)
	blocks := chat.cachedBlocks()
	if query := strings.ToLower(strings.TrimSpace(chat.search)); query != "" {
		blocks = chat.filteredBlocks(blocks, query)
	}
	t := c.Theme()
	chat.list.Key = func(i int) any { return blocks[i].key }
	chat.list.FollowEnd = chat.search == ""
	ui.List(c.Key(m.config.ID+chat.agent.Identity()), &chat.list, len(blocks), func(i int) {
		block := blocks[i]
		bc := c.Key(block.key)
		ui.Column(bc).MaxWidth(chatContentWidth).FillWidth().AlignSelf(ui.Center).Gap(8).Children(func() {
			if e := block.message; e != nil {
				if e.Role == "user" {
					ui.Column(bc).FillWidth().AlignItems(ui.End).Gap(8).Children(func() {
						if e.Text != "" {
							ui.Text(bc, e.Text).Selectable().MaxWidthPercent(85).Padding(10, 15).Radius(14).Background(t.Surface).BorderWidth(1).BorderColor(t.Border)
						}
						a.conversationImagesView(bc, m, chat, block.messageImages)
					})
				} else {
					ui.Text(bc, chat.agent.Provider()).FontSize(11).Bold().TextColor(t.TextMuted)
					if e.Text != "" {
						a.markdownView(bc, chat.markdownText(e.ID, e.Text), chat.md)
					}
					a.conversationImagesView(bc, m, chat, block.messageImages)
				}
				return
			}
			if chat.folds[block.key] == nil {
				chat.folds[block.key] = new(bool)
			}
			open := *chat.folds[block.key]
			groupTitle := fmt.Sprintf("%d 项工具调用", len(block.tools))
			preview := toolGroupSummary(block.tools)
			header := ui.Button(bc, "").Label(groupTitle).FillWidth().BorderWidth(0).Background(ui.Transparent).Radius(8).Padding(5, 6).Justify(ui.Start)
			header.Children(func() {
				ui.Row(bc).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
					chev := iconChevronRight
					if open {
						chev = iconChevronDown
					}
					ui.Icon(bc, chev).Size(12, 12).TextColor(t.TextMuted)
					ui.Icon(bc, iconWrench).Size(13, 13).TextColor(t.TextMuted)
					ui.Text(bc, groupTitle).FontSize(12).TextColor(t.Text)
					if preview != "" {
						ui.Text(bc, preview).FontSize(12).TextColor(t.TextMuted).Grow(1)
					}
				})
			})
			if header.Clicked() {
				*chat.folds[block.key] = !open
				chat.list.HoldPlace()
			}
			if *chat.folds[block.key] {
				ui.Column(bc.Key("tools")).FillWidth().Padding(2, 0, 4, 14).BorderWidth(0, 0, 0, 2).BorderColor(t.Border).Gap(4).Children(func() {
					for _, tool := range block.tools {
						tc := bc.Key(tool.key)
						if chat.folds[tool.key] == nil {
							chat.folds[tool.key] = new(bool)
						}
						name, _ := tool.value["name"].(string)
						if name == "" {
							name = "工具详情"
						}
						state, _ := tool.value["state"].(string)
						itemOpen := *chat.folds[tool.key]
						itemBtn := ui.Button(tc, "").Label(name).FillWidth().BorderWidth(0).Background(ui.Transparent).Radius(7).Padding(5, 8).Justify(ui.Start)
						itemBtn.Children(func() {
							ui.Row(tc).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
								chev := iconChevronRight
								if itemOpen {
									chev = iconChevronDown
								}
								ui.Icon(tc, chev).Size(11, 11).TextColor(t.TextMuted)
								ui.Icon(tc, iconDot).Size(7, 7).TextColor(statusColor(t, state))
								ui.Text(tc, name).FontSize(12).Bold().TextColor(t.Text)
								if state != "" {
									ui.Text(tc, statusLabel(state)).FontSize(11).TextColor(t.TextMuted)
								}
							})
						})
						if itemBtn.Clicked() {
							*chat.folds[tool.key] = !itemOpen
							chat.list.HoldPlace()
						}
						if *chat.folds[tool.key] {
							ui.Column(tc.Key("detail")).FillWidth().Background(t.Surface).BorderWidth(1).BorderColor(t.Border).Radius(8).Padding(10, 12).Gap(8).Children(func() {
								for _, field := range []struct{ key, label string }{{"input", "输入"}, {"output", "输出"}} {
									value := chat.cachedToolValue(tool.key, field.key, tool.value[field.key])
									if value == "" {
										continue
									}
									fc := tc.Key(field.key)
									ui.Text(fc, field.label).Bold().FontSize(11).TextColor(t.TextMuted)
									ui.Text(fc, value).Font("monospace").FontSize(12).Selectable()
								}
							})
						}
					}
				})
			}
			a.conversationImagesView(bc, m, chat, block.images)
		})
	}).Grow(1).Padding(16, chatGutter).Gap(18).Children(func() {
		if len(blocks) == 0 {
			if chat.loading || chat.preparing {
				ui.Row(c).Gap(10).Children(func() { ui.Spinner(c).Size(18, 18); ui.Text(c, "正在加载对话…").TextColor(t.TextMuted) })
			} else {
				ui.Text(c, "暂无消息").TextColor(t.TextMuted)
			}
		}
	})
}
