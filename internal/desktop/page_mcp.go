package desktop

import (
	"fmt"
	"sort"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func findMCP(mcpServers []bridge.MCPServerDTO, id string) *bridge.MCPServerDTO {
	for i := range mcpServers {
		if mcpServers[i].ID == id {
			return &mcpServers[i]
		}
	}
	return nil
}

func (a *App) renderMCPPage(c *ui.Context, snap bridge.Snapshot) {
	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "MCP 服务", "支持 stdio 与 Streamable HTTP；新工具默认 Deny，Schema 变化撤销旧授权并重置为 Deny；敏感值只进 DPAPI 秘密存储", func() {
			iconActionBtn(c, "mcp-add-btn", icoPlus, "添加 MCP 服务", primaryBtnStyle(), "添加 stdio 或 Streamable HTTP MCP 服务", func() {
				a.openMCPModal()
			})
		})
		if len(snap.MCPServers) == 0 {
			emptyState(c, icoPlug, "尚未添加 MCP 服务", "添加后默认停用；启用时会连接并分页发现工具，所有工具默认 Deny，需逐项授权", "添加第一个 MCP 服务", func() {
				a.openMCPModal()
			})
			return
		}
		if findMCP(snap.MCPServers, a.selectedMCPID) == nil {
			a.selectedMCPID = snap.MCPServers[0].ID
			a.schemaPreview = ""
		}
		srv := *findMCP(snap.MCPServers, a.selectedMCPID)

		ui.Split(c.Key("split-mcp"), &a.mcpListWidth,
			func() {
				a.renderMCPList(c, snap.MCPServers)
			},
			func() {
				a.renderMCPDetail(c, srv)
			},
		).SplitLimits(a.splitLimits(
			ui.SplitLimits{FirstMin: 250, FirstMax: 430, SecondMin: 520},
			ui.SplitLimits{FirstMin: 220, FirstMax: 340, SecondMin: 420},
		)).SplitReset(300).Grow(1).FillWidth()
	})
}

func (a *App) renderMCPList(c *ui.Context, servers []bridge.MCPServerDTO) {
	ui.Column(c).
		Fill().
		Background(colSurface).
		Border(1, colBorder).
		Radius(10).
		Clip().
		Children(func() {
			ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(colBorder).Children(func() {
				ui.Icon(c, icoPlug).Size(13, 13).TextColor(colTextSec)
				ui.Text(c, fmt.Sprintf("已注册服务 · %d", len(servers))).FontSize(11.5).FontWeight(600).TextColor(colTextSec).SingleLine()
			})
			ui.Scroll(c.Key("mcp-list-scroll")).
				Grow(1).
				Padding(9).
				Gap(7).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					for _, srv := range servers {
						srv := srv
						selected := srv.ID == a.selectedMCPID
						bg := colSurface
						bord := colBorder
						if selected {
							bg = colSurfaceSel
							bord = colAccent
						}
						row := ui.Column(c.Key("mcp-card-"+srv.ID)).
							Padding(9, 10).
							Gap(5).
							Radius(9).
							Background(bg).
							Border(1, bord).
							Cursor(ui.CursorPointer)
						if row.Hovered() && !selected {
							row.Background(colSurfaceHover).BorderColor(colBorderStrong)
						}
						row.Transition(hoverTransition)
						row.Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								enabledDot := colTextMuted
								if srv.Enabled {
									enabledDot = colEmerald
								}
								ui.Box(c).Size(7, 7).Radius(999).Background(enabledDot)
								ui.Text(c, srv.ID).FontSize(12.5).FontWeight(600).TextColor(colTextPrimary).SingleLine()
								tinyBadge(c, strings.ToUpper(srv.Transport), colVioletBg, colViolet)
								ui.Box(c).Grow(1)
								if srv.Connected {
									tinyBadge(c, "已连接", colEmeraldBg, colEmeraldText)
								} else if srv.Error != "" {
									ui.Icon(c, icoAlert).Size(12, 12).TextColor(colAmber)
								}
							})
							target := srv.URL
							if srv.Transport == "stdio" {
								target = srv.Executable
							}
							pathText(c, target, 10.5, colTextMuted)
							ui.Text(c, fmt.Sprintf("%d 个工具 · %s", len(srv.Tools), func() string {
								if srv.Enabled {
									return "已启用"
								}
								return "已停用"
							}())).FontSize(10).TextColor(colTextSec).SingleLine()
						}).OnClick(func() {
							a.selectedMCPID = srv.ID
							a.schemaPreview = ""
							a.confirmKey = ""
						})
					}
				})
		})
}

func (a *App) renderMCPDetail(c *ui.Context, srv bridge.MCPServerDTO) {
	toggleBusy := a.isBusy("mcp:toggle:" + srv.ID)
	refreshBusy := a.isBusy("mcp:refresh:" + srv.ID)
	removeBusy := a.isBusy("mcp:remove:" + srv.ID)

	ui.Scroll(c.Key("mcp-detail-scroll")).
		Fill().
		Padding(2, 2).
		Gap(12).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
		Children(func() {
			// ── Header ─────────────────────────────────────────────────
			ui.Column(c).
				Padding(14, 15).
				Gap(10).
				Radius(12).
				Background(colSurface).
				Border(1, colBorder).
				Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, srv.ID).FontSize(15).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						tinyBadge(c, strings.ToUpper(srv.Transport), colVioletBg, colViolet)
						if srv.Connected {
							statusPillIcon(c, icoCheck, "已连接", colEmeraldBg, colEmeraldText, colEmerald)
						} else {
							statusPillIcon(c, icoAlert, "未连接", colSurface, colTextSec, colTextMuted)
						}
						ui.Box(c).Grow(1)
						if toggleBusy || refreshBusy {
							ui.Spinner(c).Size(12, 12).TextColor(colAccent)
						}
						enabled := srv.Enabled
						sw := ui.Switch(c.Key("mcp-enabled-switch"), &enabled)
						if sw.Changed() && !toggleBusy {
							a.setMCPEnabled(srv.ID, enabled)
						}
						ui.Text(c, func() string {
							if srv.Enabled {
								return "已启用"
							}
							return "已停用"
						}()).FontSize(11.5).FontWeight(600).TextColor(func() ui.Color {
							if srv.Enabled {
								return colEmeraldText
							}
							return colTextSec
						}()).SingleLine()
					})

					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						actionBtn(c, "mcp-refresh-btn", icoRefresh, "刷新工具列表", ghostBtnStyle(), "重新连接并分页发现工具；新工具或 Schema 变化的工具会重置为 Deny（耗时操作，异步执行）", refreshBusy || toggleBusy, refreshBusy, func() {
							a.refreshMCP(srv.ID)
						})
						ui.Box(c).Grow(1)
						if a.confirmKey == "mcp-remove:"+srv.ID {
							actionBtn(c, "mcp-remove-confirm", icoCheck, "确认移除", dangerBtnStyle(), "确认移除该 MCP 服务及其工具授权", removeBusy, removeBusy, func() {
								a.removeMCP(srv.ID)
							})
							miniIconBtn(c, "mcp-remove-cancel", icoX, "取消", colTextSec, "", func() {
								a.confirmKey = ""
							})
						} else {
							actionBtn(c, "mcp-remove-btn", icoTrash, "移除服务", dangerBtnStyle(), "移除服务并关闭会话（立即收紧）", false, false, func() {
								a.confirmKey = "mcp-remove:" + srv.ID
							})
						}
					})

					if toggleBusy {
						infoBanner(c, colAccentBg, colAccentBorder, colAccent, icoRefresh, "正在连接并刷新工具列表（最长 20 秒）…")
					}
					if srv.Error != "" {
						errorText(c, "连接/刷新失败："+srv.Error)
					}

					// Connection details
					ui.Row(c).Gap(7).Wrap().Children(func() {
						if srv.Transport == "stdio" {
							metaChip(c, "mcp-exe", "EXE", srv.Executable, colTextBody, func() {
								c.WriteClipboard(srv.Executable)
								c.Toast("已复制可执行文件路径")
							})
							if len(srv.Args) > 0 {
								metaChip(c, "mcp-args", "ARGS", strings.Join(srv.Args, " "), colTextSec, func() {
									c.WriteClipboard(strings.Join(srv.Args, " "))
									c.Toast("已复制参数")
								})
							}
						} else {
							metaChip(c, "mcp-url", "URL", srv.URL, colAccent, func() {
								c.WriteClipboard(srv.URL)
								c.Toast("已复制 URL")
							})
						}
					})

					// Secret refs (never values)
					if len(srv.EnvRefs) > 0 || len(srv.HeadersRefs) > 0 {
						ui.Column(c).Padding(9, 10).Gap(5).Radius(8).Background(colCodeBg).Border(1, colBorder).Children(func() {
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								ui.Icon(c, icoLock).Size(12, 12).TextColor(colVioletBright)
								hintText(c, "秘密引用（值存于 DPAPI 秘密存储，界面与快照均不回显）", 10.5, colTextSec)
							})
							if len(srv.EnvRefs) > 0 {
								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "ENV").FontSize(10).FontWeight(700).TextColor(colTextMuted).SingleLine()
									for _, name := range sortedMapKeys(srv.EnvRefs) {
										ui.Box(c.Key("mcp-env-"+name)).Padding(2, 7).Radius(5).Background(colSurface).Border(1, colBorder).
											MaxWidthPercent(100).Shrink(1).MinWidth(0).Children(func() {
											pathText(c, name+" ← "+srv.EnvRefs[name], 10.5, colTextBody)
										})
									}
								})
							}
							if len(srv.HeadersRefs) > 0 {
								ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
									ui.Text(c, "HEADER").FontSize(10).FontWeight(700).TextColor(colTextMuted).SingleLine()
									for _, name := range sortedMapKeys(srv.HeadersRefs) {
										ui.Box(c.Key("mcp-header-"+name)).Padding(2, 7).Radius(5).Background(colSurface).Border(1, colBorder).
											MaxWidthPercent(100).Shrink(1).MinWidth(0).Children(func() {
											pathText(c, name+" ← "+srv.HeadersRefs[name], 10.5, colTextBody)
										})
									}
								})
							}
						})
					}
				})

			// ── Tools ──────────────────────────────────────────────────
			ui.Column(c).Padding(13, 14).Gap(9).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "MCP 工具与授权").FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
					ui.Text(c, fmt.Sprintf("%d 个工具", len(srv.Tools))).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
					ui.Box(c).Grow(1)
					hintText(c, "新工具默认 Deny · Schema 变化自动撤销旧授权", 10.5, colTextMuted)
				})
				if len(srv.Tools) == 0 {
					if refreshBusy || toggleBusy {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Padding(8, 4).Children(func() {
							ui.Spinner(c).Size(12, 12).TextColor(colAccent)
							ui.Text(c, "正在发现工具…").FontSize(11.5).TextColor(colTextSec)
						})
					} else {
						infoBanner(c, colSurface, colBorder, colTextSec, icoInfo, "尚无工具列表：启用并刷新后展示；新发现的工具默认 Deny。")
					}
					return
				}
				for _, tool := range srv.Tools {
					tool := tool
					a.renderMCPToolRow(c, srv, tool)
				}
			})
		})
}

func (a *App) renderMCPToolRow(c *ui.Context, srv bridge.MCPServerDTO, tool bridge.MCPToolDTO) {
	previewKey := srv.ID + "|" + tool.Name
	showSchema := a.schemaPreview == previewKey
	ui.Column(c).
		Padding(9, 10).
		Gap(6).
		Radius(9).
		Background(colCodeBg).
		Border(1, colBorder).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Column(c).Gap(2).Grow(1).MinWidth(0).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, tool.Name).FontSize(12).FontWeight(700).Font("monospace").TextColor(colTextPrimary).SingleLine()
						if tool.Title != "" && tool.Title != tool.Name {
							ui.Text(c, tool.Title).FontSize(10.5).TextColor(colTextMuted).SingleLine()
						}
						if tool.SchemaChanged {
							tinyBadge(c, "Schema 已变化 · 已重置 Deny", colAmberBg, colAmberText)
						}
					})
					if tool.Description != "" {
						ui.Text(c, tool.Description).FontSize(10.5).LineHeight(1.35).TextColor(colTextSec)
					}
				})
				policyControl(c, "mcp-policy-"+previewKey, tool.Policy, false, func(p string) {
					a.setMCPToolPolicy(srv.ID, tool.Name, p)
				})
			})
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				miniIconBtn(c, "mcp-schema-toggle-"+previewKey, icoScroll, func() string {
					if showSchema {
						return "收起 Schema"
					}
					return "查看 inputSchema"
				}(), colAccent, "预览工具 inputSchema", func() {
					if showSchema {
						a.schemaPreview = ""
					} else {
						a.schemaPreview = previewKey
					}
				})
				if tool.SchemaHash != "" {
					hash := tool.SchemaHash
					if len(hash) > 12 {
						hash = hash[:12]
					}
					ui.Text(c, "hash "+hash).FontSize(9.5).Font("monospace").TextColor(colTextMuted).SingleLine()
				}
			})
			if showSchema {
				body := prettyJSON(tool.Schema)
				if strings.TrimSpace(body) == "" || body == "null" {
					body = "(该工具未提供 inputSchema)"
				}
				codeBlockCard(c, "mcp-schema-"+previewKey, "INPUT SCHEMA", tool.Name, body, colVioletBright, colBorder, colCanvas, ui.Hex("#ddd6fe"), 260, func() {
					c.WriteClipboard(body)
					c.Toast("已复制 inputSchema")
				})
			}
		})
}

func sortedMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ── MCP actions ─────────────────────────────────────────────────────────

func (a *App) openMCPModal() {
	a.mcpForm = defaultMCPForm()
	a.mcpModalOpen = true
	a.confirmKey = ""
}

func (a *App) setMCPEnabled(id string, enabled bool) {
	key := "mcp:toggle:" + id
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.SetMCPEnabled(id, enabled)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("切换 MCP 启停失败：" + err.Error())
			return
		}
		if enabled {
			a.pushToast("已启用并刷新 MCP 服务 " + id + "（新工具默认 Deny）")
		} else {
			a.pushToast("已停用 MCP 服务 " + id)
		}
	})
}

func (a *App) refreshMCP(id string) {
	key := "mcp:refresh:" + id
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.RefreshMCP(id)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("刷新 MCP 失败：" + friendlyError(err))
			return
		}
		a.pushToast("已刷新 MCP 工具列表：" + id)
	})
}

func (a *App) setMCPToolPolicy(serverID, tool, policy string) {
	if a.svc == nil {
		return
	}
	if err := a.svc.SetMCPToolPolicy(serverID, tool, policy); err != nil {
		a.pushToast("设置 MCP 工具策略失败：" + err.Error())
		return
	}
	a.pushToast(fmt.Sprintf("%s.%s → %s", serverID, tool, policyLabel(policy)))
	a.invalidateWindow()
}

func (a *App) removeMCP(id string) {
	key := "mcp:remove:" + id
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		return a.svc.RemoveMCPServer(id)
	}, func(err error) {
		if err != nil {
			a.pushToast("移除 MCP 服务失败：" + err.Error())
			return
		}
		a.confirmKey = ""
		if a.selectedMCPID == id {
			a.selectedMCPID = ""
			a.schemaPreview = ""
		}
		a.pushToast("已移除 MCP 服务 " + id)
	})
}
