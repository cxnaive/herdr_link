package main

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/cxnaive/herdr-desktop/internal/relay"
	"github.com/egoist/mygo/ui"
)

type agentGroup struct {
	key, title, cwd string
	order           int
	agents          []relay.Agent
	activity        relay.AgentActivity
	workspace       relay.Workspace
}

func groupKey(parts ...string) string { b, _ := json.Marshal(parts); return string(b) }
func machineGroups(m *machine) []agentGroup {
	groups := []agentGroup{}
	positions := map[string]int{}
	for _, w := range m.workspaces {
		key := groupKey(m.config.ID, w.ServerSessionID, w.ID)
		title := w.Label
		if title == "" {
			title = path.Base(w.Cwd)
		}
		if title == "." || title == "/" || title == "" {
			title = "未命名项目"
		}
		positions[key] = len(groups)
		groups = append(groups, agentGroup{key: key, title: title, cwd: w.Cwd, order: w.Number, workspace: w})
	}
	for _, agent := range m.agents {
		id := agent.WorkspaceID
		if id == "" {
			id = "cwd:" + agent.Cwd
		}
		key := groupKey(m.config.ID, agent.ServerSessionID, id)
		index, ok := positions[key]
		if !ok {
			title := agent.WorkspaceLabel
			if title == "" {
				title = agent.Project
			}
			if title == "" {
				title = path.Base(agent.Cwd)
			}
			if title == "." || title == "/" || title == "" {
				title = "未命名项目"
			}
			index = len(groups)
			positions[key] = index
			groups = append(groups, agentGroup{key: key, title: title, cwd: agent.Cwd, order: 100000})
		}
		groups[index].agents = append(groups[index].agents, agent)
	}
	for i := range groups {
		slices.SortStableFunc(groups[i].agents, func(x, y relay.Agent) int {
			xo, yo := x.TabOrder, y.TabOrder
			if xo == 0 {
				xo = x.TabNumber
			}
			if yo == 0 {
				yo = y.TabNumber
			}
			if xo < yo {
				return -1
			}
			if xo > yo {
				return 1
			}
			return strings.Compare(x.TabID, y.TabID)
		})
		groups[i].activity = relay.CountAgentActivity(groups[i].agents)
	}
	slices.SortStableFunc(groups, func(x, y agentGroup) int {
		if x.order < y.order {
			return -1
		}
		if x.order > y.order {
			return 1
		}
		return strings.Compare(x.title, y.title)
	})
	return groups
}
func (a *application) toggleGroup(key string) {
	a.collapsed[key] = !a.collapsed[key]
	if a.store != nil {
		if err := a.store.saveSidebarGroups(a.collapsed); err != nil {
			a.status = "未能保存菜单状态"
		}
	}
}
func activityPill(c *ui.Context, label string, count int, color ui.Color) {
	t := c.Theme()
	ui.Row(c).AlignItems(ui.Center).Gap(4).Padding(1, 7).Radius(99).
		Background(t.Surface.Mix(color, 0.14)).BorderWidth(1).BorderColor(t.Surface.Mix(color, 0.34)).
		Label(label + " " + fmtCount(count)).Shrink(0).Children(func() {
		ui.Icon(c, iconDot).Size(6, 6).TextColor(color)
		ui.RichText(c,
			ui.Span{Text: label + " ", Weight: 600, Color: color},
			ui.Span{Text: fmtCount(count), Weight: 700, Size: 11.5, Color: color},
		).FontSize(10.5)
	})
}
func activitySummaryView(c *ui.Context, activity relay.AgentActivity, online, ready bool) {
	t := c.Theme()
	if !online || !ready {
		text := activity.Summary(online, ready)
		if activity.Terminals > 0 {
			text += " · " + fmtCount(activity.Terminals) + " 个终端"
		}
		ui.Text(c, text).FontSize(11).TextColor(t.TextMuted).Padding(0, 6, 2, 22)
		return
	}
	spans := make([]ui.Span, 0, 8)
	if activity.Running > 0 {
		spans = append(spans,
			ui.Span{Text: "运行中 ", Weight: 600, Color: t.Accent},
			ui.Span{Text: fmtCount(activity.Running), Weight: 700, Size: 12, Color: t.Accent, Background: t.Surface.Mix(t.Accent, 0.14), Radius: 4, PaddingX: 4, PaddingY: 1},
		)
	} else {
		spans = append(spans, ui.Span{Text: "运行中 0"})
	}
	if activity.Waiting > 0 {
		spans = append(spans,
			ui.Span{Text: " · "},
			ui.Span{Text: "待处理 ", Weight: 600, Color: t.Warning},
			ui.Span{Text: fmtCount(activity.Waiting), Weight: 700, Size: 12, Color: t.Warning, Background: t.Surface.Mix(t.Warning, 0.14), Radius: 4, PaddingX: 4, PaddingY: 1},
		)
	}
	if activity.Unknown > 0 {
		spans = append(spans, ui.Span{Text: " · 待确认 " + fmtCount(activity.Unknown)})
	}
	if activity.Terminals > 0 {
		spans = append(spans, ui.Span{Text: " · " + fmtCount(activity.Terminals) + " 个终端"})
	}
	ui.RichText(c, spans...).FontSize(11).TextColor(t.TextMuted).Padding(0, 6, 2, 22)
}
func disclosure(c *ui.Context, label string, collapsed bool, count int, icon *ui.SVG, activeColor ui.Color) bool {
	t := c.Theme()
	chev := iconChevronDown
	if collapsed {
		chev = iconChevronRight
	}
	iconColor := t.TextMuted
	if activeColor != (ui.Color{}) {
		iconColor = activeColor
	}
	b := ui.Button(c, "").Label(label).FillWidth().BorderWidth(0).Background(ui.Transparent).Radius(7).Padding(5, 6).Justify(ui.Start)
	b.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, chev).Size(12, 12).TextColor(t.TextMuted)
			if icon != nil {
				ui.Icon(c, icon).Size(13, 13).TextColor(iconColor)
			}
			ui.Text(c, label).Bold().FontSize(12).TextColor(t.Text).Grow(1)
			if count >= 0 {
				ui.Text(c, fmtCount(count)).FontSize(11).TextColor(t.TextMuted)
			}
		})
	})
	return b.Clicked()
}
func fmtCount(n int) string { b, _ := json.Marshal(n); return string(b) }
func (a *application) sidebarView(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Fill().Background(t.Surface).BorderWidth(0, 1, 0, 0).BorderColor(t.Border).Padding(12, 10, 10, 10).Gap(10).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Padding(2, 4).Gap(8).Children(func() {
			ui.Image(c, brandIcon).Size(22, 22)
			ui.Text(c, "Herdr Link").Bold().FontSize(14).Grow(1)
		})
		ui.TextInput(c, &a.query).Placeholder("搜索电脑、项目、Agent…").Label("搜索 Agent").Background(t.Background).Radius(8)
		query := strings.ToLower(strings.TrimSpace(a.query))
		ui.Scroll(c).Grow(1).Gap(10).Children(func() {
			for _, m := range a.machines {
				activity := relay.CountAgentActivity(m.agents)
				groups := machineGroups(m)
				visible := []agentGroup{}
				for _, g := range groups {
					parentMatch := strings.Contains(strings.ToLower(m.config.Name+" "+g.title+" "+g.cwd), query)
					filtered := g
					filtered.agents = nil
					for _, agent := range g.agents {
						if parentMatch || strings.Contains(strings.ToLower(agent.Title()+" "+agent.Provider()+" "+agent.Cwd), query) {
							filtered.agents = append(filtered.agents, agent)
						}
					}
					if parentMatch || len(filtered.agents) > 0 {
						visible = append(visible, filtered)
					}
				}
				if query != "" && len(visible) == 0 && !strings.Contains(strings.ToLower(m.config.Name), query) {
					continue
				}
				mc := c.Key("machine:" + m.config.ID)
				key := groupKey("computer", m.config.ID)
				collapsed := a.collapsed[key] && query == ""
				onlineReady := (m.session != nil || a.demo) && (m.inventoryReady || a.demo)
				ui.Column(mc).Gap(2).Children(func() {
					ui.Row(mc).AlignItems(ui.Center).Gap(2).Children(func() {
						ui.Column(mc).Grow(1).MinWidth(0).Children(func() {
							if disclosure(mc, m.config.Name, collapsed, activity.Agents, iconLaptop, ui.Color{}) && query == "" {
								a.toggleGroup(key)
								collapsed = a.collapsed[key]
							}
						})
						ui.Toolbar(mc, func() {
							if !a.demo && m.session == nil && ui.Button(mc, "重连").FontSize(11).Clicked() {
								a.connect(m)
							}
							menuBtn := ui.Button(mc, "").Label("管理电脑 "+m.config.Name).Padding(4, 5)
							menuBtn.Children(func() { ui.Icon(mc, iconMore).Size(14, 14).TextColor(t.TextMuted) })
							menuBtn.Menu(func(menu *ui.Menu) { a.computerMenu(menu, m) })
						}).Label("电脑操作 " + m.config.Name)
					})
					if !a.demo && m.session == nil && m.status != "" {
						ui.Row(mc).Padding(0, 6, 2, 22).Gap(6).AlignItems(ui.Center).Children(func() {
							if strings.Contains(m.status, "正在") {
								ui.Spinner(mc).Size(11, 11)
							}
							ui.Text(mc, m.status).FontSize(11).TextColor(t.TextMuted).Grow(1)
						})
					}
					activitySummaryView(mc, activity, m.session != nil || a.demo, m.inventoryReady || a.demo)
					if collapsed {
						return
					}
					for _, g := range visible {
						gc := mc.Key(g.key)
						closed := a.collapsed[g.key] && query == ""
						projRunning, projWaiting := 0, 0
						if onlineReady {
							projRunning, projWaiting = g.activity.Running, g.activity.Waiting
						}
						var folderColor ui.Color
						if projRunning > 0 {
							folderColor = t.Accent
						} else if projWaiting > 0 {
							folderColor = t.Warning
						}
						ui.Column(gc).Padding(2, 0, 0, 10).Gap(2).ContextMenu(func(menu *ui.Menu) {
							if g.workspace.ID != "" {
								a.projectMenu(menu, m, g.workspace)
							}
						}).Children(func() {
							ui.Row(gc).AlignItems(ui.Center).Gap(2).Children(func() {
								ui.Column(gc).Grow(1).MinWidth(0).Children(func() {
									if disclosure(gc, g.title, closed, -1, iconFolder, folderColor) && query == "" {
										a.toggleGroup(g.key)
										closed = a.collapsed[g.key]
									}
								})
								if g.workspace.ID != "" {
									ui.Toolbar(gc, func() {
										termBtn := ui.Button(gc, "").Label("在 "+g.title+" 新建终端").Disabled(!managementReady(m) || g.workspace.ServerSessionID != "primary" || !m.capabilities["terminal_create_v1"]).Padding(4, 5)
										termBtn.Children(func() { ui.Icon(gc, iconTerminal).Size(13, 13).TextColor(t.TextMuted) })
										if termBtn.Clicked() {
											a.openProject(m, g.workspace, "terminal_create")
										}
										addBtn := ui.Button(gc, "").Label("在 "+g.title+" 新建 Agent").Disabled(!managementReady(m) || g.workspace.ServerSessionID != "primary" || len(m.profiles) == 0).Padding(4, 5)
										addBtn.Children(func() { ui.Icon(gc, iconPlus).Size(13, 13).TextColor(t.TextMuted) })
										if addBtn.Clicked() {
											a.openLaunch(m, g.workspace)
										}
									}).Label("项目操作 " + g.title)
								}
							})
							if projRunning > 0 || projWaiting > 0 {
								ui.Row(gc).Padding(0, 6, 3, 24).Gap(6).AlignItems(ui.Center).Children(func() {
									if projRunning > 0 {
										activityPill(gc, "运行中", projRunning, t.Accent)
									}
									if projWaiting > 0 {
										activityPill(gc, "待处理", projWaiting, t.Warning)
									}
								})
							}
							if closed {
								return
							}
							for _, agent := range g.agents {
								ac := gc.Key(agent.PaneID)
								selected := a.selectedMachine == m.config.ID && a.selectedAgent == agent.PaneID
								button := ui.Button(ac, "").Label(agent.Title()).Selected(selected).FillWidth().Radius(8).Padding(7, 9).Justify(ui.Start)
								button.ContextMenu(func(menu *ui.Menu) { a.agentMenu(menu, m, agent) })
								if selected {
									button.Background(t.Background).BorderWidth(1).BorderColor(t.Border)
								} else {
									button.BorderWidth(0).Background(ui.Transparent)
								}
								button.Children(func() {
									ui.Row(ac).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
										ui.Icon(ac, iconDot).Size(8, 8).TextColor(statusColor(t, agent.Status))
										ui.Column(ac).Grow(1).MinWidth(0).Gap(1).Children(func() {
											title := ui.Text(ac, agent.Title()).FontSize(13).TextColor(t.Text)
											if selected {
												title.Bold()
											}
											statusText := statusLabel(agent.Status)
											if agent.Status == "working" || agent.Status == "blocked" {
												ui.RichText(ac,
													ui.Span{Text: agent.Provider() + " · "},
													ui.Span{Text: statusText, Weight: 600, Color: statusColor(t, agent.Status)},
												).FontSize(11).TextColor(t.TextMuted)
											} else {
												ui.Text(ac, agent.Provider()+" · "+statusText).FontSize(11).TextColor(t.TextMuted)
											}
										})
									})
								})
								if button.Clicked() {
									a.selectAgent(m, agent)
								}
							}
							if len(g.agents) == 0 {
								ui.Text(gc, "暂无 Agent").FontSize(11).TextColor(t.TextMuted).Padding(6, 14)
							}
						})
					}
					if len(groups) == 0 {
						ui.Text(mc, "暂无项目").FontSize(11).TextColor(t.TextMuted).Padding(6, 18)
					}
				})
			}
		})
		ui.Row(c).BorderWidth(1, 0, 0, 0).BorderColor(t.Border).Padding(8, 2, 0, 2).AlignItems(ui.Center).Children(func() {
			ui.Toolbar(c, func() {
				addBtn := ui.Button(c, "").Label("添加电脑").Disabled(a.store == nil && !a.demo).Padding(6, 8)
				addBtn.Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPlus).Size(14, 14).TextColor(t.TextMuted)
						ui.Text(c, "添加电脑").FontSize(12).TextColor(t.Text)
					})
				})
				if addBtn.Clicked() {
					a.saveCurrentDraft()
					a.pairing = true
				}
				ui.Spacer(c)
				themeBtn := ui.Button(c, "").Label("外观").Padding(6, 8)
				themeBtn.Children(func() {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, iconPalette).Size(14, 14).TextColor(t.TextMuted)
						ui.Text(c, "外观").FontSize(12).TextColor(t.TextMuted)
					})
				})
				if themeBtn.Clicked() {
					a.appearanceOpen = true
				}
			}).FillWidth().Label("侧栏底栏")
		})
	})
}
