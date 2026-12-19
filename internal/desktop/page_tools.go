package desktop

import (
	"fmt"
	"sort"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func pathKey(path []string) string { return strings.Join(path, "\x00") }

func groupKey(toolID string, path []string) string { return toolID + "|" + pathKey(path) }

func cmdPathLabel(path []string) string {
	if len(path) == 0 {
		return "(整条命令)"
	}
	return strings.Join(path, " ")
}

func findTool(tools []bridge.ToolDTO, id string) *bridge.ToolDTO {
	for i := range tools {
		if tools[i].ID == id {
			return &tools[i]
		}
	}
	return nil
}

func identityBadge(state string) (label string, bg, fg ui.Color) {
	switch state {
	case "ok":
		return "身份已确认", colEmeraldBg, colEmeraldText
	case "changed":
		return "程序已变更 · 需重新扫描", colAmberBg, colAmberText
	case "missing":
		return "可执行文件缺失", colDangerBg, colDangerText
	default:
		return "身份未记录", colSurface, colTextSec
	}
}

func effectivePolicy(tool bridge.ToolDTO, path []string) string {
	key := pathKey(path)
	for _, r := range tool.Rules {
		if pathKey(r.Path) == key {
			return r.Policy
		}
	}
	return bridge.PolicyDeny
}

func (a *App) renderToolsPage(c *ui.Context, snap bridge.Snapshot) {
	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "CLI 工具", "仅暴露显式添加并启用的 CLI 工具；子命令默认 Deny（Fail-Closed），硬黑名单永久锁定不可覆盖", func() {
			iconActionBtn(c, "tools-add-btn", icoPlus, "添加工具", primaryBtnStyle(), "从内置 30 个预设或自定义绝对路径 exe 添加", func() {
				a.openToolModal()
			})
		})
		if len(snap.Tools) == 0 {
			emptyState(c, icoWrench, "尚未添加 CLI 工具", "添加后默认停用、所有候选子命令均为 Deny；请扫描一级子命令（分组可懒加载展开二级）并按需逐项授权", "添加第一个工具", func() {
				a.openToolModal()
			})
			return
		}
		if findTool(snap.Tools, a.selectedToolID) == nil {
			a.selectedToolID = snap.Tools[0].ID
		}
		tool := *findTool(snap.Tools, a.selectedToolID)

		ui.Split(c.Key("split-tools"), &a.toolListWidth,
			func() {
				a.renderToolList(c, snap.Tools)
			},
			func() {
				a.renderToolDetail(c, tool)
			},
		).SplitLimits(a.splitLimits(
			ui.SplitLimits{FirstMin: 240, FirstMax: 420, SecondMin: 520},
			ui.SplitLimits{FirstMin: 220, FirstMax: 340, SecondMin: 420},
		)).SplitReset(290).Grow(1).FillWidth()
	})
}

func (a *App) renderToolList(c *ui.Context, tools []bridge.ToolDTO) {
	ui.Column(c).
		Fill().
		Background(colSurface).
		Border(1, colBorder).
		Radius(10).
		Clip().
		Children(func() {
			ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(colBorder).Children(func() {
				ui.Icon(c, icoWrench).Size(13, 13).TextColor(colTextSec)
				ui.Text(c, fmt.Sprintf("已注册工具 · %d", len(tools))).FontSize(11.5).FontWeight(600).TextColor(colTextSec).SingleLine()
			})
			ui.Scroll(c.Key("tool-list-scroll")).
				Grow(1).
				Padding(9).
				Gap(7).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					for _, t := range tools {
						t := t
						selected := t.ID == a.selectedToolID
						bg := colSurface
						bord := colBorder
						if selected {
							bg = colSurfaceSel
							bord = colAccent
						}
						row := ui.Column(c.Key("tool-card-"+t.ID)).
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
								dotCol := colTextMuted
								if t.Enabled {
									dotCol = colEmerald
								}
								ui.Box(c).Size(7, 7).Radius(999).Background(dotCol)
								ui.Text(c, t.ID).FontSize(12.5).FontWeight(600).TextColor(colTextPrimary).SingleLine().Shrink(1).MinWidth(0)
								if t.Preset != "" {
									tinyBadge(c, t.Preset, colAccentBg, colAccent)
								} else {
									tinyBadge(c, "自定义", colSurface, colTextSec)
								}
								ui.Box(c).Grow(1)
								if t.SingleCommand {
									tinyBadge(c, "单命令", colVioletBg, colViolet)
								}
							})
							pathText(c, t.Executable, 10.5, colTextMuted)
							ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
								allow, review := ruleCounts(t)
								ui.Text(c, fmt.Sprintf("Allow %d · Review %d · 子命令 %d", allow, review, len(t.Commands))).
									FontSize(10).Font("monospace").TextColor(colTextSec).SingleLine()
								ui.Box(c).Grow(1)
								if t.IdentityState == "changed" || t.IdentityState == "missing" {
									ui.Icon(c, icoAlert).Size(11, 11).TextColor(colAmber)
								}
							})
						}).OnClick(func() {
							a.selectedToolID = t.ID
							a.confirmKey = ""
							a.outputTab = 0
						})
					}
				})
		})
}

func ruleCounts(t bridge.ToolDTO) (allow, review int) {
	for _, r := range t.Rules {
		switch r.Policy {
		case bridge.PolicyAllow:
			allow++
		case bridge.PolicyReview:
			review++
		}
	}
	return allow, review
}

func (a *App) renderToolDetail(c *ui.Context, tool bridge.ToolDTO) {
	scanBusy := a.isBusy("tool:scan:" + tool.ID)
	enableBusy := a.isBusy("tool:enable:" + tool.ID)
	removeBusy := a.isBusy("tool:remove:" + tool.ID)

	ui.Scroll(c.Key("tool-detail-scroll")).
		Fill().
		Padding(2, 2).
		Gap(12).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
		Children(func() {
			// ── Tool header ────────────────────────────────────────────
			ui.Column(c).
				Padding(14, 15).
				Gap(10).
				Radius(12).
				Background(colSurface).
				Border(1, colBorder).
				Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Text(c, tool.ID).FontSize(15).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						if tool.Preset != "" {
							tinyBadge(c, "预设 · "+tool.Preset, colAccentBg, colAccent)
						} else {
							tinyBadge(c, "自定义 exe", colSurface, colTextSec)
						}
						if tool.SingleCommand {
							tinyBadge(c, "单命令模式", colVioletBg, colViolet)
						}
						idLabel, idBg, idFg := identityBadge(tool.IdentityState)
						tinyBadge(c, idLabel, idBg, idFg)
						ui.Box(c).Grow(1)
						if enableBusy {
							ui.Spinner(c).Size(12, 12).TextColor(colAccent)
						}
						enabled := tool.Enabled
						sw := ui.Switch(c.Key("tool-enabled-switch"), &enabled)
						if sw.Changed() && !enableBusy {
							a.setToolEnabled(tool.ID, enabled)
						}
						ui.Text(c, func() string {
							if tool.Enabled {
								return "已启用"
							}
							return "已停用"
						}()).FontSize(11.5).FontWeight(600).TextColor(func() ui.Color {
							if tool.Enabled {
								return colEmeraldText
							}
							return colTextSec
						}()).SingleLine()
					})

					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Text(c, "可执行文件").FontSize(10.5).FontWeight(600).TextColor(colTextMuted).SingleLine()
						pathText(c, tool.Executable, 11.5, colTextBody)
						ui.Box(c).Grow(1)
						miniIconBtn(c, "tool-copy-exe", icoCopy, "复制", colTextSec, "复制可执行文件路径", func() {
							c.WriteClipboard(tool.Executable)
							c.Toast("已复制可执行文件路径")
						})
					})

					ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
						actionBtn(c, "tool-scan-btn", icoRefresh, "扫描一级子命令", ghostBtnStyle(), "重新计算程序身份并探测一级 --help（耗时操作，异步执行）", scanBusy, scanBusy, func() {
							a.scanTool(tool.ID)
						})
						if !tool.SingleCommand {
							actionBtn(c, "tool-manual-btn", icoPlus, "手动补填子命令", ghostBtnStyle(), "探测不到 help 时手动补充叶子命令路径（以空格分隔，如 mod tidy）", false, false, func() {
								a.manualModalOpen = true
								a.manualToolID = tool.ID
								a.manualPath = ""
								a.manualErr = ""
							})
						}
						ui.Box(c).Grow(1)
						if a.confirmKey == "tool-remove:"+tool.ID {
							actionBtn(c, "tool-remove-confirm", icoCheck, "确认移除", dangerBtnStyle(), "确认移除工具及其所有规则", removeBusy, removeBusy, func() {
								a.removeTool(tool.ID)
							})
							miniIconBtn(c, "tool-remove-cancel", icoX, "取消", colTextSec, "", func() {
								a.confirmKey = ""
							})
						} else {
							actionBtn(c, "tool-remove-btn", icoTrash, "移除工具", dangerBtnStyle(), "移除注册的工具与策略（立即收紧）", false, false, func() {
								a.confirmKey = "tool-remove:" + tool.ID
							})
						}
					})

					if tool.TimeoutSecs > 0 {
						ui.Text(c, fmt.Sprintf("单任务超时设置：%d 秒", tool.TimeoutSecs)).FontSize(10.5).TextColor(colTextMuted)
					}
					if tool.HelpScannedAt != "" {
						ui.Text(c, "最近扫描："+fmtTime(tool.HelpScannedAt)).FontSize(10.5).TextColor(colTextMuted)
					}
					if tool.HelpError != "" {
						helpLines := 0
						if a.vp.Compact {
							helpLines = 2
						}
						infoBannerLines(c, colAmberBg, colAmberBorder, colAmberText, icoAlert, "上次 --help 探测提示："+tool.HelpError, helpLines)
					}
				})

			// ── Hard deny policies ─────────────────────────────────────
			if len(tool.HardDenyFlags) > 0 || len(tool.HardDenyPaths) > 0 {
				collapsed := a.vp.Compact
				if v, ok := a.hardDenyCollapsed[tool.ID]; ok {
					collapsed = v
				}
				ui.Column(c).Padding(10, 13).Gap(8).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Icon(c, icoLock).Size(13, 13).TextColor(colDanger)
						ui.Text(c, "不可覆盖的硬黑名单").FontSize(11.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						summary := fmt.Sprintf("%d 条路径 · %d 个参数", len(tool.HardDenyPaths), len(tool.HardDenyFlags))
						ui.Box(c).Padding(1, 7).Radius(5).Background(colDangerBg).Border(1, colDangerBorder).Children(func() {
							ui.Text(c, summary).FontSize(10).Font("monospace").FontWeight(600).TextColor(colDangerText).SingleLine()
						})
						ui.Box(c).Grow(1)
						if !collapsed {
							hintText(c, "由内置预设固定，SetToolPolicy 无法解锁", 10.5, colTextMuted)
						}
						toggleIcon, toggleLabel := icoChevronDown, "收起"
						if collapsed {
							toggleIcon, toggleLabel = icoChevronRight, "展开明细"
						}
						miniIconBtn(c, "tool-hard-deny-toggle", toggleIcon, toggleLabel, colTextSec, "收起或展开硬黑名单明细", func() {
							if a.hardDenyCollapsed == nil {
								a.hardDenyCollapsed = map[string]bool{}
							}
							a.hardDenyCollapsed[tool.ID] = !collapsed
						})
					})
					if collapsed {
						return
					}
					if len(tool.HardDenyPaths) > 0 {
						ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, "硬锁路径").FontSize(10.5).FontWeight(600).TextColor(colTextMuted).SingleLine()
							for i, p := range tool.HardDenyPaths {
								label := cmdPathLabel(p)
								ui.Box(c.Key(fmt.Sprintf("hd-path-%d-%d", i, len(p)))).Padding(2, 7).Radius(5).Background(colDangerBg).Border(1, colDangerBorder).Children(func() {
									ui.Text(c, label).FontSize(10.5).Font("monospace").TextColor(colDangerText).SingleLine()
								})
							}
						})
					}
					if len(tool.HardDenyFlags) > 0 {
						ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
							ui.Text(c, "硬锁参数").FontSize(10.5).FontWeight(600).TextColor(colTextMuted).SingleLine()
							for i, f := range tool.HardDenyFlags {
								ui.Box(c.Key(fmt.Sprintf("hd-flag-%d", i))).Padding(2, 7).Radius(5).Background(colDangerBg).Border(1, colDangerBorder).Children(func() {
									ui.Text(c, f).FontSize(10.5).Font("monospace").TextColor(colDangerText).SingleLine()
								})
							}
						})
					}
				})
			}

			// ── Commands ───────────────────────────────────────────────
			ui.Column(c).Padding(13, 14).Gap(8).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Text(c, "子命令策略").FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
					hintText(c, "三态：Allow 直接放行 / Review 人工审批 / Deny 拒绝（默认）", 10.5, colTextMuted)
					ui.Box(c).Grow(1)
					if scanBusy {
						ui.Spinner(c).Size(12, 12).TextColor(colAccent)
						ui.Text(c, "扫描中…").FontSize(10.5).TextColor(colAccent).SingleLine()
					}
				})
				if tool.SingleCommand {
					ui.Text(c, "单命令工具不解析子命令：整条命令使用同一条策略，参数由预设参数校验器逐项审查。").
						FontSize(11).TextColor(colTextSec)
					cmd := bridge.CommandInfo{Path: []string{}, Name: "(single command)", IsLeaf: true, Policy: effectivePolicy(tool, nil)}
					if len(tool.Commands) > 0 {
						cmd = tool.Commands[0]
					}
					if !cmd.HardDenied {
						cmd.Policy = effectivePolicy(tool, cmd.Path)
					}
					a.renderCommandRow(c, tool, cmd, 0)
					return
				}
				kids := a.commandChildren(tool, nil)
				if len(kids) == 0 {
					if scanBusy {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Padding(8, 4).Children(func() {
							ui.Spinner(c).Size(12, 12).TextColor(colAccent)
							ui.Text(c, "正在探测 --help 并解析一级子命令…").FontSize(11.5).TextColor(colTextSec)
						})
					} else {
						infoBanner(c, colSurface, colBorder, colTextSec, icoInfo, "尚未发现一级子命令。点击上方『扫描一级子命令』或『手动补填子命令』。")
					}
					return
				}
				for _, node := range kids {
					a.renderCommandTree(c, tool, node, 0)
				}
			})
		})
}

func (a *App) commandChildren(tool bridge.ToolDTO, parentPath []string) []bridge.CommandInfo {
	key := groupKey(tool.ID, parentPath)
	merged := map[string]bridge.CommandInfo{}
	order := make([]string, 0, 8)
	add := func(ci bridge.CommandInfo) {
		if !isDirectChild(ci.Path, parentPath) {
			return
		}
		k := pathKey(ci.Path)
		prev, ok := merged[k]
		if !ok {
			merged[k] = ci
			order = append(order, k)
			return
		}
		if prev.Description == "" && ci.Description != "" {
			prev.Description = ci.Description
		}
		if ci.HardDenied && !prev.HardDenied {
			prev.HardDenied = true
			prev.HardReason = ci.HardReason
		}
		merged[k] = prev
	}
	for _, ci := range tool.Commands {
		add(ci)
	}
	for _, ci := range a.groupKids[key] {
		add(ci)
	}
	out := make([]bridge.CommandInfo, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.Join(out[i].Path, " ") < strings.Join(out[j].Path, " ")
	})
	return out
}

func isDirectChild(path, parent []string) bool {
	if len(path) != len(parent)+1 {
		return false
	}
	for i := range parent {
		if path[i] != parent[i] {
			return false
		}
	}
	return true
}

func (a *App) renderCommandTree(c *ui.Context, tool bridge.ToolDTO, node bridge.CommandInfo, depth int) {
	key := groupKey(tool.ID, node.Path)
	if node.HardDenied {
		a.renderHardDeniedRow(c, node, depth)
		return
	}
	if node.IsLeaf {
		// Refresh policy from current rules so cached group children stay in sync.
		node.Policy = effectivePolicy(tool, node.Path)
		a.renderCommandRow(c, tool, node, depth)
		return
	}
	// Group row: expandable, lazily probes level-2 help.
	expanded := a.expandedGroups[key]
	busy := a.isBusy("group:" + key)
	stateText := "展开二级"
	if busy {
		stateText = "展开中…"
	} else if expanded {
		stateText = "收起"
	}
	row := ui.ButtonBase(c.Key("cmd-group-"+key)).
		Row().
		AlignItems(ui.Center).
		Gap(8).
		Padding(6, 9).
		Radius(8).
		Background(colSurfaceHover).
		Border(1, colBorderStrong).
		Cursor(ui.CursorPointer).
		Label("命令分组 " + node.Name + "，" + stateText)
	if row.Hovered() {
		row.Background(colElevated).BorderColor(colAccentBorder)
	}
	row.Transition(hoverTransition)
	row.Children(func() {
		ui.Box(c).Size(18, 18).Radius(5).Background(colCodeBg).Border(1, colBorder).
			AlignItems(ui.Center).Justify(ui.Center).Children(func() {
			if expanded {
				ui.Icon(c, icoChevronDown).Size(11, 11).TextColor(colTextSec)
			} else {
				ui.Icon(c, icoChevronRight).Size(11, 11).TextColor(colTextSec)
			}
		})
		ui.Text(c, node.Name).FontSize(11.5).FontWeight(700).Font("monospace").TextColor(colTextPrimary).SingleLine()
		tinyBadge(c, "分组", colCodeBg, colTextSec)
		if node.Description != "" {
			hintText(c, node.Description, 10.5, colTextMuted)
		}
		ui.Box(c).Grow(1)
		if busy {
			ui.Spinner(c).Size(11, 11).TextColor(colAccent)
		}
		ui.Text(c, stateText).FontSize(10).FontWeight(600).TextColor(func() ui.Color {
			if busy {
				return colAccent
			}
			return colTextMuted
		}()).SingleLine()
	}).OnClick(func() {
		a.toggleGroup(tool.ID, node.Path)
	})

	if expanded {
		// Children sit under a guide line so the second level reads as nested.
		ui.Column(c.Key("cmd-kids-"+key)).
			MarginLeft(9).
			PaddingLeft(14).
			PaddingTop(5).
			Gap(5).
			BorderWidth(0, 0, 0, 1).
			BorderColor(colBorderStrong).
			Children(func() {
				if errMsg := a.toolGroupErr[key]; errMsg != "" {
					errorText(c, "展开失败："+errMsg)
				}
				kids := a.commandChildren(tool, node.Path)
				if len(kids) == 0 && !busy {
					ui.Row(c).Padding(4, 8).Children(func() {
						ui.Text(c, "未发现二级子命令；可手动补填叶子命令（如 "+cmdPathLabel(node.Path)+" <sub>）。").FontSize(10.5).TextColor(colTextMuted)
					})
				}
				for _, kid := range kids {
					a.renderCommandTree(c, tool, kid, depth+1)
				}
			})
	}
}

// renderHardDeniedRow is the red, permanently locked row. It never renders a
// policy control: the lock is the only thing the user can see or read.
func (a *App) renderHardDeniedRow(c *ui.Context, node bridge.CommandInfo, depth int) {
	reason := node.HardReason
	if reason == "" {
		reason = "该命令属于内置预设硬黑名单"
	}
	ui.Row(c.Key("cmd-hard-"+pathKey(node.Path))).
		AlignItems(ui.Center).
		Gap(8).
		Radius(8).
		Background(colDangerBg).
		Border(1, colDangerBorder).
		Clip().
		Children(func() {
			ui.Box(c).Width(3).FillHeight().Background(colDangerSolid)
			ui.Box(c).Padding(7, 4, 7, 6).Children(func() {
				ui.Icon(c, icoLock).Size(13, 13).TextColor(colDanger)
			})
			ui.Text(c, node.Name).FontSize(11.5).FontWeight(700).Font("monospace").TextColor(colDangerText).SingleLine()
			ui.Box(c).Padding(2, 7).Radius(5).Background(colDangerChip).Border(1, colDangerSolid).Children(func() {
				ui.Text(c, "永久锁定 · 不可覆盖").FontSize(9.5).FontWeight(700).TextColor(colDangerText).SingleLine()
			})
			reasonText := ui.Text(c, reason).FontSize(10.5).TextColor(colDangerDim).SingleLine().Shrink(1).MinWidth(0)
			if reasonText.Truncated() {
				reasonText.Tooltip(reason)
			}
			ui.Box(c).Grow(1)
			ui.Box(c).Padding(7, 8, 7, 0).Children(func() {
				ui.Icon(c, icoBan).Size(12, 12).TextColor(colDanger)
			})
		})
}

func (a *App) renderCommandRow(c *ui.Context, tool bridge.ToolDTO, node bridge.CommandInfo, depth int) {
	if node.HardDenied {
		// Defense in depth: a hard-denied node never gets a policy control.
		a.renderHardDeniedRow(c, node, depth)
		return
	}
	key := "cmd-leaf-" + tool.ID + "-" + pathKey(node.Path)
	ui.Column(c.Key("cmd-row-"+key)).
		Padding(6, 8).
		Gap(5).
		Radius(8).
		Background(colCodeBg).
		Border(1, colBorder).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Box(c).Size(5, 5).Radius(999).Background(policyVisualFor(node.Policy).accent)
				label := node.Name
				if tool.SingleCommand {
					label = "(single command) 整条命令"
				}
				ui.Text(c, label).FontSize(11.5).FontWeight(700).Font("monospace").TextColor(colTextPrimary).SingleLine()
				if node.Source != "" {
					tinyBadge(c, node.Source, colSurface, colTextMuted)
				}
				if node.Description != "" {
					hintText(c, node.Description, 10.5, colTextMuted)
				}
				ui.Box(c).Grow(1)
				policyControl(c, "policy-"+key, node.Policy, false, func(p string) {
					a.setToolPolicy(tool.ID, node.Path, p)
				})
			})
		})
}

// ── Tool actions ────────────────────────────────────────────────────────

func (a *App) openToolModal() {
	a.toolForm = defaultToolForm()
	a.toolModalOpen = true
	a.confirmKey = ""
}

func (a *App) setToolEnabled(id string, enabled bool) {
	key := "tool:enable:" + id
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		return a.svc.SetToolEnabled(id, enabled)
	}, func(err error) {
		if err != nil {
			a.pushToast("切换工具启停失败：" + err.Error())
			return
		}
		if enabled {
			a.pushToast("已启用工具 " + id + "（请确认已授权所需子命令）")
		} else {
			a.pushToast("已停用工具 " + id)
		}
	})
}

func (a *App) scanTool(id string) {
	key := "tool:scan:" + id
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.ScanTool(id)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("扫描失败：" + err.Error())
			return
		}
		// Clear lazily-expanded group caches for this tool.
		prefix := id + "|"
		for k := range a.groupKids {
			if strings.HasPrefix(k, prefix) {
				delete(a.groupKids, k)
			}
		}
		for k := range a.toolGroupErr {
			if strings.HasPrefix(k, prefix) {
				delete(a.toolGroupErr, k)
			}
		}
		a.pushToast("已扫描 " + id + " 的一级子命令")
	})
}

func (a *App) toggleGroup(toolID string, path []string) {
	key := groupKey(toolID, path)
	if a.expandedGroups[key] {
		delete(a.expandedGroups, key)
		return
	}
	a.expandedGroups[key] = true
	if _, loaded := a.groupKids[key]; loaded {
		return
	}
	var kids []bridge.CommandInfo
	a.runAsync("group:"+key, func() error {
		var err error
		kids, err = a.svc.ExpandToolGroup(toolID, path)
		return err
	}, func(err error) {
		if err != nil {
			a.toolGroupErr[key] = friendlyError(err)
		} else {
			a.groupKids[key] = kids
			delete(a.toolGroupErr, key)
		}
	})
}

func (a *App) setToolPolicy(toolID string, path []string, policy string) {
	if a.svc == nil {
		return
	}
	if err := a.svc.SetToolPolicy(toolID, path, policy); err != nil {
		if strings.Contains(err.Error(), "hard_denied_locked") {
			a.pushToast("永久锁定项不可覆盖：" + err.Error())
		} else {
			a.pushToast("设置策略失败：" + err.Error())
		}
		return
	}
	a.pushToast(fmt.Sprintf("%s · %s → %s", toolID, cmdPathLabel(path), policyLabel(policy)))
	a.invalidateWindow()
}

func (a *App) removeTool(id string) {
	if a.svc == nil {
		return
	}
	if a.isBusy("tool:remove:" + id) {
		return
	}
	a.runAsync("tool:remove:"+id, func() error {
		return a.svc.RemoveTool(id)
	}, func(err error) {
		if err != nil {
			a.pushToast("移除工具失败：" + err.Error())
			return
		}
		prefix := id + "|"
		for k := range a.expandedGroups {
			if strings.HasPrefix(k, prefix) {
				delete(a.expandedGroups, k)
			}
		}
		for k := range a.groupKids {
			if strings.HasPrefix(k, prefix) {
				delete(a.groupKids, k)
			}
		}
		for k := range a.toolGroupErr {
			if strings.HasPrefix(k, prefix) {
				delete(a.toolGroupErr, k)
			}
		}
		a.confirmKey = ""
		if a.selectedToolID == id {
			a.selectedToolID = ""
		}
		a.pushToast("已移除工具 " + id)
	})
}

func (a *App) submitManualCommand() {
	toolID := a.manualToolID
	raw := strings.TrimSpace(a.manualPath)
	if raw == "" {
		a.manualErr = "请输入叶子子命令路径（例如 mod tidy）"
		return
	}
	tokens := strings.Fields(raw)
	if len(tokens) == 0 {
		a.manualErr = "请输入叶子子命令路径"
		return
	}
	if a.svc == nil {
		a.manualErr = "服务不可用"
		return
	}
	if err := a.svc.AddManualCommand(toolID, tokens); err != nil {
		a.manualErr = err.Error()
		return
	}
	a.manualModalOpen = false
	a.manualPath = ""
	a.manualErr = ""
	a.pushToast("已手动补填子命令：" + cmdPathLabel(tokens) + "（默认 Deny，请授权）")
	a.invalidateWindow()
}
