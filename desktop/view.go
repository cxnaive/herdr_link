package main

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/herdr-terminal"
	"github.com/egoist/mygo/ui"
)

func (a *application) adjustZoom(delta int) {
	p := a.appearance
	p.Zoom = p.zoomPercent() + delta
	a.changeAppearance(p)
}
func (a *application) resetZoom() {
	p := a.appearance
	p.Zoom = 0
	a.changeAppearance(p)
}
func (a *application) modalWidth(c *ui.Context, preferred float32) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return preferred
	}
	limit := winW - 48
	if limit < 320 {
		limit = 320
	}
	if preferred > limit {
		return limit
	}
	return preferred
}
func (a *application) modalBodyHeight(c *ui.Context, preferred float32) float32 {
	_, winH := c.Size()
	if winH <= 0 {
		return preferred
	}
	limit := winH - 220
	if limit < 180 {
		limit = 180
	}
	if preferred > limit {
		return limit
	}
	return preferred
}
func (a *application) sidePanelWidth(c *ui.Context, maxW, minW, ratio float32) float32 {
	winW, _ := c.Size()
	if winW <= 0 {
		return maxW
	}
	avail := winW - a.sidebar
	if avail <= 0 {
		return minW
	}
	w := avail * ratio
	if w > maxW {
		return maxW
	}
	if w < minW {
		return minW
	}
	return w
}
func (a *application) view(c *ui.Context) {
	c.SetZoom(a.appearance.zoomFactor())
	c.OnWindowShortcut(ui.Cmd, ui.KeyEqual, func() { a.adjustZoom(zoomStep) })
	c.OnWindowShortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() { a.adjustZoom(zoomStep) })
	c.OnWindowShortcut(ui.Cmd, ui.KeyMinus, func() { a.adjustZoom(-zoomStep) })
	c.OnWindowShortcut(ui.Cmd, ui.Key0, func() { a.resetZoom() })
	theme := a.interfaceTheme(c.Theme())
	c.SetTheme(theme)
	ui.Column(c).Fill().Background(theme.Background).Children(func() {
		ui.Split(c, &a.sidebar, func() { a.sidebarView(c) }, func() {
			if a.pairing {
				a.pairView(c)
			} else {
				a.workspaceView(c)
			}
		}).SplitReset(260).Grow(1)
		if a.status != "" {
			ui.Text(c, a.status).FontSize(12).TextColor(theme.TextMuted).Padding(8, 16).FillWidth().Background(theme.Surface).Selectable()
		}
	})
	a.imageDialog(c)
	a.managementView(c)
	a.toolsView(c)
	a.projectView(c)
	a.devicesView(c)
	a.fileAccessView(c)
	a.appearanceView(c)
}
func statusLabel(s string) string {
	switch s {
	case "working", "running", "busy", "in_progress", "started":
		return "运行中"
	case "blocked", "waiting", "needs_input", "pending":
		return "等待处理"
	case "done", "completed", "finished", "success":
		return "已完成"
	case "error", "failed":
		return "失败"
	case "interrupted":
		return "已中断"
	case "stopped", "exited", "ended":
		return "已结束"
	case "idle", "ready":
		return "空闲"
	default:
		return "状态未知"
	}
}
func (a *application) pairView(c *ui.Context) {
	t := c.Theme()
	ui.Scroll(c).Fill().Padding(40).Gap(18).Children(func() {
		ui.Text(c, "连接你的电脑").FontSize(26).Bold()
		intro := "粘贴邀请链接，连接运行 Agent 的电脑。"
		if localRelaySupported() {
			intro = "连接本机 Relay，或粘贴邀请连接远程电脑。"
		}
		ui.Text(c, intro).TextColor(t.TextMuted).Wrap()
		ui.Text(c, "电脑名称").FontSize(12)
		ui.TextInput(c, &a.pairName).Placeholder("例如：开发电脑").Label("电脑名称").MaxWidth(620)
		a.localRelayView(c)
		ui.Text(c, "远程电脑邀请").FontSize(12)
		ui.TextInput(c, &a.pairLink).Password().Placeholder("herdr-tcp://…").Label("配对邀请").MaxWidth(620)
		ui.Text(c, "邀请链接有效期为 10 分钟。").FontSize(12).TextColor(t.TextMuted).MaxWidth(620)
		ui.Row(c).Gap(10).Children(func() {
			label := "连接电脑"
			if a.pairBusy {
				label = "正在保存…"
			}
			if ui.PrimaryButton(c, label).Disabled(a.pairBusy || a.local.connecting || a.store == nil || a.pairLink == "").Clicked() {
				a.pair()
			}
			if len(a.machines) > 0 && ui.Button(c, "返回工作台").Disabled(a.pairBusy || a.local.connecting).Clicked() {
				a.pairing = false
			}
		})
		ui.Text(c, "连接信息加密保存在此设备。").FontSize(12).TextColor(t.TextMuted)
	})
}
func (a *application) workspaceView(c *ui.Context) {
	t := c.Theme()
	m, chat := a.selected()
	if chat == nil {
		if !a.demo && a.store == nil && (a.storeSlow || a.storeError != "") {
			ui.Column(c).Fill().Center().Padding(32).Children(func() {
				ui.Column(c).MaxWidth(520).FillWidth().Padding(24).Gap(12).Radius(14).Background(t.Surface).BorderWidth(1).BorderColor(t.Border).Children(func() {
					if a.storeError != "" {
						ui.Text(c, "无法打开本机加密凭据").FontSize(20).Bold().TextColor(t.Warning)
						ui.Text(c, a.storeError).FontSize(13).TextColor(t.Text).Wrap().Selectable()
						ui.Text(c, storageSlowHint(runtime.GOOS)).FontSize(12).TextColor(t.TextMuted).Wrap().Selectable()
						if ui.PrimaryButton(c, "重试打开凭据").Clicked() {
							a.startStorageLoad()
						}
					} else {
						ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
							ui.Spinner(c).Size(18, 18)
							ui.Text(c, "正在等待系统凭据解锁…").FontSize(20).Bold()
						})
						ui.Text(c, storageSlowHint(runtime.GOOS)).FontSize(13).TextColor(t.TextMuted).Wrap().Selectable()
						if ui.Button(c, "重新尝试").Clicked() {
							a.startStorageLoad()
						}
					}
				})
			})
			return
		}
		ui.Column(c).Fill().Center().Gap(15).Children(func() {
			ui.Text(c, "你的 Agent 工作台").FontSize(26).Bold()
			ui.Text(c, "连接电脑，然后从左侧选择一个 Agent。").TextColor(t.TextMuted)
			if ui.PrimaryButton(c, "添加电脑").Disabled(a.store == nil).Clicked() {
				a.pairing = true
			}
		})
		return
	}
	ui.Column(c).Fill().Children(func() {
		ui.Column(c).Padding(10, 20).Gap(6).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Background(t.Background).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				label, timer, spin := chat.run.display(chat.agent, m.session != nil || a.demo, m.capabilities["agent_run_state_v1"], time.Now())
				if spin {
					ui.Spinner(c).Size(14, 14)
				} else {
					ui.Icon(c, iconDot).Size(8, 8).TextColor(statusColor(t, chat.agent.Status))
				}
				ui.Text(c, chat.agent.Title()).FontSize(16).Bold().MaxLines(1).Ellipsis("…").Shrink(0)
				meta := m.config.Name
				if chat.agent.Project != "" {
					meta += " · " + chat.agent.Project
				}
				if label != "" {
					meta += " · " + label
				}
				if timer != "" {
					meta += " · " + timer
				}
				ui.Text(c, meta).FontSize(12).TextColor(t.TextMuted).MaxLines(1).Ellipsis("…").MinWidth(0).Grow(1)
				if a.demo {
					ui.Text(c, "演示").FontSize(11).TextColor(t.Warning).Padding(2, 7).Radius(6).Background(t.Surface).Shrink(0)
				}
				if chat.agent.TerminalOnly {
					ui.Text(c, "终端").FontSize(12).TextColor(t.TextMuted)
					a.setMode(1)
				} else {
					mode := a.mode
					ui.Segmented(c, &mode, "对话", "终端").Label("主视图")
					a.setMode(mode)
				}
				ui.Toolbar(c, func() {
					if a.mode == 0 {
						searchFg := t.TextMuted
						if chat.searchOpen {
							searchFg = t.AccentText
						}
						searchBtn := ui.Button(c, "").Label("查找").Selected(chat.searchOpen).Padding(5, 7)
						searchBtn.Children(func() { ui.Icon(c, iconSearch).Size(15, 15).TextColor(searchFg) })
						if searchBtn.Clicked() {
							chat.searchOpen = !chat.searchOpen
							if !chat.searchOpen {
								chat.search = ""
							}
						}
					}
					fileIconFg, fileTextFg := t.TextMuted, t.Text
					if a.files {
						fileIconFg, fileTextFg = t.AccentText, t.AccentText
					}
					fileBtn := ui.Button(c, "").Label("文件").Selected(a.files).Padding(5, 8)
					fileBtn.Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, iconFolder).Size(15, 15).TextColor(fileIconFg)
							ui.Text(c, "文件").FontSize(12).TextColor(fileTextFg)
						})
					})
					if fileBtn.Clicked() {
						a.files = !a.files
						a.details = false
						if a.files {
							a.ensureFiles(m, chat)
						} else if chat.files != nil {
							chat.files.closePreview()
						}
					}
					infoFg := t.TextMuted
					if a.details {
						infoFg = t.AccentText
					}
					infoBtn := ui.Button(c, "").Label("详情").Selected(a.details).Padding(5, 7)
					infoBtn.Children(func() { ui.Icon(c, iconInfo).Size(15, 15).TextColor(infoFg) })
					if infoBtn.Clicked() {
						a.details = !a.details
						a.files = false
						if chat.files != nil {
							chat.files.closePreview()
						}
					}
					moreBtn := ui.Button(c, "").Label("管理").Padding(5, 7)
					moreBtn.Children(func() { ui.Icon(c, iconMore).Size(15, 15).TextColor(t.TextMuted) })
					moreBtn.Menu(func(menu *ui.Menu) {
						if a.mode == 0 && m.session != nil && !chat.loading {
							if menu.Item("刷新对话").Chosen() {
								a.loadHistory(false)
							}
							if menu.Item("加载全部历史").Chosen() {
								a.loadAllHistory()
							}
							menu.Separator()
						}
						a.agentMenu(menu, m, chat.agent)
					})
				}).Label("工作区操作")
			})
			a.operationNotice(c, operationKey(m, chat.agent))
		})
		mainAndDetail := func() {
			ui.Row(c).Fill().Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).FillHeight().Children(func() {
					if a.mode == 1 {
						a.terminalView(c, m, chat)
					} else {
						a.chatView(c, m, chat)
					}
				})
				if a.details {
					a.detailView(c, m, chat)
				}
			})
		}
		if a.files && filesFor(chat).expanded {
			ui.Row(c).Grow(1).Children(func() {
				if a.details {
					a.detailView(c, m, chat)
				}
				a.fileView(c, m, chat)
			})
		} else if a.files {
			if a.filesSplit < 20 || a.filesSplit > 85 {
				a.filesSplit = 63
			}
			ui.SplitPercent(c, &a.filesSplit, mainAndDetail, func() {
				a.fileView(c, m, chat)
			}).SplitReset(63).Grow(1)
		} else {
			ui.Row(c).Grow(1).Children(mainAndDetail)
		}
	})
}
func (a *application) chatView(c *ui.Context, m *machine, chat *conversation) {
	t := c.Theme()
	if chat.message != "" {
		ui.Row(c).FillWidth().MaxWidth(chatContentWidth+2*chatGutter).AlignSelf(ui.Center).Padding(8, chatGutter, 0, chatGutter).Children(func() {
			ui.Text(c, chat.message).FontSize(12).TextColor(t.Warning).Padding(8, 12).Radius(8).Background(t.Surface).FillWidth().Selectable()
		})
	}
	hasQuickActions := chat.next != "" || (!chat.loading && (chat.historyWork != nil || chat.historyBookmark.Paused)) || (len(chat.entries) > 0 && (chat.search != "" || !chat.list.AtEnd()))
	if hasQuickActions {
		ui.Row(c).FillWidth().MaxWidth(chatContentWidth+2*chatGutter).AlignSelf(ui.Center).Padding(6, chatGutter, 0, chatGutter).Children(func() {
			ui.Toolbar(c, func() {
				if chat.next != "" && ui.Button(c, "加载更早消息").Disabled(chat.loading).FontSize(12).Clicked() {
					a.loadHistory(true)
				}
				if !chat.loading && (chat.historyWork != nil || chat.historyBookmark.Paused) && ui.Button(c, "继续加载").Disabled(m.session == nil).FontSize(12).Clicked() {
					a.resumeHistory()
				}
				ui.Spacer(c)
				if len(chat.entries) > 0 && (chat.search != "" || !chat.list.AtEnd()) && ui.Button(c, "回到最新").FontSize(12).Clicked() {
					chat.search = ""
					chat.list.ScrollToEnd()
				}
			}).FillWidth().Label("对话导航")
		})
	}
	if chat.loading || chat.preparing {
		ui.Row(c).FillWidth().MaxWidth(chatContentWidth+2*chatGutter).AlignSelf(ui.Center).Padding(6, chatGutter, 0, chatGutter).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			ui.Spinner(c).Size(14, 14)
			label := chat.historyLabel()
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
			if chat.historyProgress > 0 {
				ui.Progress(c, chat.historyProgress).Width(120)
			}
			ui.Toolbar(c, func() {
				if ui.Button(c, "取消加载").FontSize(12).Clicked() {
					a.cancelHistoryLoad(chat, true)
					chat.lastCached = time.Time{}
					a.cacheHistory(m, chat)
				}
			}).Label("加载操作")
		})
	}
	if chat.searchOpen {
		ui.Column(c).FillWidth().MaxWidth(chatContentWidth+2*chatGutter).AlignSelf(ui.Center).Padding(8, chatGutter, 0, chatGutter).Children(func() {
			ui.TextInput(c, &chat.search).Label("查找对话").Placeholder("查找已加载的消息和工具输出…").Background(t.Surface).Radius(8)
		})
	}
	a.timelineView(c, m, chat)
	a.interactionView(c, m, chat)
	ui.Column(c).FillWidth().MaxWidth(chatContentWidth+2*chatGutter+2).AlignSelf(ui.Center).Padding(8, chatGutter-1, 18, chatGutter-1).Gap(8).Children(func() {
		a.attachmentsView(c, m, chat)
		if chat.uncertain {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Padding(8, 12).Radius(10).Background(t.Surface).BorderWidth(1).BorderColor(t.Border).Children(func() {
				ui.Text(c, "上次投递尚未确认，建议核对终端后再发。").FontSize(12).TextColor(t.Warning).Grow(1)
				if ui.Button(c, "忽略并继续").Disabled(chat.pending).FontSize(12).Clicked() {
					if a.store != nil {
						if err := a.store.saveDraft(m.config.ID+":"+chat.agent.Identity(), chat.draft, false); err != nil {
							a.status = err.Error()
						} else {
							chat.uncertain = false
						}
					} else {
						chat.uncertain = false
					}
				}
			})
		}
		ui.Column(c).FillWidth().Radius(14).Background(t.Background).BorderWidth(1).BorderColor(t.Border).Children(func() {
			ui.TextArea(c, &chat.draft).Lines(2, 7).Placeholder("给 Agent 一个任务…").Label("对话输入").BorderWidth(0).Background(ui.Transparent).Padding(12, 14, 6, 14).Disabled(chat.pending).OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					chat.draft = k.Text()
					a.send()
					return true
				}
				return false
			})
			ui.Row(c).AlignItems(ui.Center).Padding(4, 10, 8, 10).Gap(6).Children(func() {
				ui.Toolbar(c, func() {
					attachBtn := ui.Button(c, "").Label("添加附件").Disabled(!uploadEnabled(m, chat)).Padding(5, 7)
					attachBtn.Children(func() { ui.Icon(c, iconPaperclip).Size(15, 15).TextColor(t.TextMuted) })
					attachBtn.Menu(func(menu *ui.Menu) {
						if menu.Item("选择文件…").Chosen() {
							a.pickAttachments(m, chat)
						}
						if menu.Item("粘贴图片或文件").Chosen() {
							a.pasteAttachments(m, chat)
						}
					})
					cmdBtn := ui.Button(c, "").Label("指令").Disabled(m.session == nil || !chat.agent.CanChat()).Padding(5, 7)
					cmdBtn.Children(func() {
						ui.Icon(c, iconCommand).Size(15, 15).TextColor(t.TextMuted)
					})
					if cmdBtn.Clicked() {
						a.openTools(m, chat.agent, "commands")
					}
				}).Label("输入工具")
				hint := "Enter 发送 · Shift+Enter 换行"
				if !chat.agent.CanChat() {
					hint = "主会话未确认，可使用终端"
				}
				if a.demo {
					hint = "演示模式"
				}
				ui.Text(c, hint).TextColor(t.TextMuted).FontSize(11).Grow(1)
				canSend := a.agentWriteAllowed(m, chat.agent, "submit_prompt") && !chat.uploading && chat.agent.Status != "blocked" && (strings.TrimSpace(chat.draft) != "" || len(chat.attachments) > 0)
				if chat.pending {
					ui.Spinner(c).Size(15, 15)
				}
				sendBtn := ui.PrimaryButton(c, "").Label("发送").Radius(10).Padding(6, 12).Disabled(!canSend)
				sendBtn.Children(func() {
					ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconArrowUp).Size(14, 14).TextColor(t.AccentText)
						ui.Text(c, "发送").FontSize(12).Bold().TextColor(t.AccentText)
					})
				})
				if sendBtn.Clicked() {
					a.send()
				}
			})
		})
	})
}
func (a *application) terminalView(c *ui.Context, m *machine, chat *conversation) {
	t := c.Theme()
	ui.Row(c).Padding(6, 20).Gap(10).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(t.Border).Children(func() {
		label := m.termState
		if label == "" {
			label = "尚未连接"
		}
		ui.Text(c, label).FontSize(12).TextColor(t.TextMuted).Grow(1)
		ui.Toolbar(c, func() {
			if ui.Button(c, "终端配色").FontSize(12).Clicked() {
				a.appearanceOpen = true
			}
			if m.term != nil && ui.Button(c, "查找终端").Selected(chat.terminalSearchOpen).FontSize(12).Clicked() {
				chat.terminalSearchOpen = !chat.terminalSearchOpen
				if !chat.terminalSearchOpen {
					m.term.EndSearch()
				}
			}
			if m.term != nil && ui.Button(c, "断开终端").FontSize(12).Clicked() {
				m.termManualDisconnect = m.termIdentity
				a.releaseMachineTerminal(m, "已断开，远端 Agent 继续运行")
			}
		}).Label("终端操作")
	})
	if m.term != nil && m.termIdentity == chat.agent.TerminalIdentity() {
		if chat.terminalSearchOpen {
			ui.Row(c).Padding(6, 20).Gap(8).AlignItems(ui.Center).Children(func() {
				before := chat.terminalSearch
				ui.TextInput(c, &chat.terminalSearch).Label("终端查找内容").Placeholder("查找终端输出").Grow(1)
				if before != chat.terminalSearch {
					m.term.Search(chat.terminalSearch)
				}
				state := m.term.SearchStatus()
				ui.Text(c, fmt.Sprintf("%d / %d", state.Selected, state.Total)).FontSize(12)
				if ui.Button(c, "上一个").Clicked() {
					m.term.SearchPrevious()
				}
				if ui.Button(c, "下一个").Clicked() {
					m.term.SearchNext()
				}
			})
		}
		terminal.View(c.Key("terminal:"+m.termIdentity), m.term).Grow(1).FillWidth().AutoFocus()
		return
	}
	ui.Column(c).Grow(1).FillWidth().Center().Gap(14).Children(func() {
		ui.Text(c, "原生终端").FontSize(22).Bold()
		ui.Text(c, "连接后即可操作当前 Agent。").TextColor(t.TextMuted).FontSize(13)
		label := "连接原生终端"
		if a.demo {
			label = "打开本机终端"
		}
		if ui.PrimaryButton(c, label).Disabled(m.opening).Clicked() {
			a.openTerminal()
		}
	})
}
func (a *application) detailView(c *ui.Context, m *machine, chat *conversation) {
	t := c.Theme()
	ui.Scroll(c).Width(a.sidePanelWidth(c, 290, 220, 0.34)).FillHeight().Padding(20).Gap(14).BorderWidth(0, 0, 0, 1).BorderColor(t.Border).Children(func() {
		ui.Text(c, "会话详情").Bold().FontSize(15)
		for _, row := range [][2]string{{"电脑", m.config.Name}, {"项目", chat.agent.Project}, {"工作目录", chat.agent.Cwd}, {"Agent", chat.agent.Agent}, {"会话 ID", chat.agent.AgentSessionID}, {"连接", m.status}} {
			rc := c.Key(row[0])
			ui.Text(rc, row[0]).FontSize(11).TextColor(t.TextMuted)
			ui.Text(rc, row[1]).FontSize(12).Selectable()
		}
	})
}
