package desktop

import (
	"fmt"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func (a *App) view(c *ui.Context) {
	if a.theme == nil {
		a.theme = buildAppTheme()
	}
	c.SetTheme(a.theme)

	for _, msg := range a.takeToasts() {
		c.Toast(msg)
	}

	var snap bridge.Snapshot
	if a.svc != nil {
		snap = a.svc.Snapshot()
	}

	// Escape closes inline confirmations.
	if a.confirmKey != "" && !c.FocusTakesText() && c.Shortcut(0, ui.KeyEscape) {
		a.confirmKey = ""
	}

	a.renderRoot(c, snap)
}

// renderRoot draws the whole window (top bar, banners, sidebar, page and
// modals) from an already-resolved snapshot. view() resolves the live
// snapshot; snapshot tests render this directly with synthetic states.
func (a *App) renderRoot(c *ui.Context, snap bridge.Snapshot) {
	if a.theme == nil {
		a.theme = buildAppTheme()
	}
	c.SetTheme(a.theme)
	a.vp = measure(c)

	ui.Column(c).Fill().Background(colCanvas).Children(func() {
		a.renderTopBar(c, snap)

		if snap.Fault != "" {
			ui.Row(c).
				Padding(9, a.vp.PadH+2).
				Gap(10).
				AlignItems(ui.Center).
				Background(colDangerBg).
				BorderWidth(0, 0, 1, 0).
				BorderColor(colDangerBorder).
				Children(func() {
					ui.Icon(c, icoAlert).Size(14, 14).TextColor(colDanger)
					ui.Text(c, "服务故障").FontSize(11.5).FontWeight(700).TextColor(colDangerText).SingleLine()
					ui.Text(c, snap.Fault).FontSize(11.5).TextColor(colDangerText).Selectable().Grow(1)
				})
		}

		if snap.Paused {
			a.renderPausedBanner(c, snap)
		}

		ui.Row(c).Grow(1).FillWidth().Children(func() {
			a.renderSidebar(c, snap)
			ui.Column(c).Grow(1).FillHeight().Background(colCanvas).Clip().Children(func() {
				a.renderPage(c, snap)
			})
		})
	})

	// Focused modals always render last.
	a.renderModals(c, snap)
}

func (a *App) renderPage(c *ui.Context, snap bridge.Snapshot) {
	switch a.page {
	case pageTools:
		a.renderToolsPage(c, snap)
	case pageMCP:
		a.renderMCPPage(c, snap)
	case pageWorkspace:
		a.renderWorkspacePage(c, snap)
	case pageSecurity:
		a.renderSecurityPage(c, snap)
	case pageAudit:
		a.renderAuditPage(c, snap)
	default:
		a.renderTasksPage(c, snap)
	}
}

func (a *App) renderTopBar(c *ui.Context, snap bridge.Snapshot) {
	showPipe := a.vp.W >= 1040
	ui.Row(c).
		Height(62).
		Padding(0, a.vp.PadH).
		Gap(10).
		AlignItems(ui.Center).
		Background(colHeader).
		BorderWidth(0, 0, 1, 0).
		BorderColor(colBorder).
		Children(func() {
			// Brand identity
			ui.Row(c).AlignItems(ui.Center).Gap(11).Children(func() {
				ui.Box(c).
					Size(34, 34).
					Radius(10).
					Gradient(ui.Hex("#122a46"), ui.Hex("#241b45"), 135).
					Border(1, colAccentBorder).
					Shadow(0, 4, 12, 0, ui.RGBA(14, 165, 233, 0.22)).
					AlignItems(ui.Center).
					Justify(ui.Center).
					Children(func() {
						ui.Icon(c, icoShield).Size(17, 17).TextColor(colAccent)
					})
				ui.Column(c).Gap(2).Children(func() {
					ui.Text(c, "gemini-bridge").FontSize(14).FontWeight(700).TextColor(colTextPrimary).SingleLine()
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						// Listener / service state: icon + text, never colour alone.
						switch {
						case snap.Fault != "":
							statusPillIcon(c, icoAlert, "服务故障", colDangerBg, colDangerText, colDanger)
						case snap.ServiceRunning:
							statusPillIcon(c, icoActivity, "管道监听中", colEmeraldBg, colEmeraldText, colEmerald)
						default:
							statusPillIcon(c, icoAlert, "服务未启动", colAmberBg, colAmberText, colAmber)
						}
						if showPipe && snap.PipeName != "" {
							pipeBtn := ui.ButtonBase(c.Key("top-pipe")).
								Row().
								AlignItems(ui.Center).
								Cursor(ui.CursorPointer).
								Label("复制管道地址").
								Tooltip("点击复制管道地址")
							if pipeBtn.Hovered() {
								pipeBtn.Background(colSurface).Radius(4)
							}
							pipeBtn.Transition(hoverTransition)
							pipeBtn.Children(func() {
								ui.Text(c, snap.PipeName).FontSize(10.5).Font("monospace").TextColor(colTextSec).SingleLine()
							}).OnClick(func() {
								c.WriteClipboard(snap.PipeName)
								c.Toast("已复制管道地址：" + snap.PipeName)
							})
						}
					})
				})
			})

			ui.Box(c).Grow(1)

			// Pending / running counters are direct navigation entries.
			a.topCounter(c, "top-pending", "待审批", snap.PendingReview, colAmber, colAmberBg, colAmberText, func() {
				a.goTasks(taskTabPending)
			})
			a.topCounter(c, "top-running", "运行中", snap.Running, colAccent, colAccentBg, ui.Hex("#bae6fd"), func() {
				a.goTasks(taskTabRunning)
			})
			if snap.Queued > 0 {
				a.topCounter(c, "top-queued", "排队", snap.Queued, colVioletBright, colVioletBg, colViolet, func() {
					a.goTasks(taskTabRunning)
				})
			}

			ui.Box(c).Width(1).Height(22).Background(colBorder)

			// Strict mode indicator (no token shown here)
			if snap.Auth.Strict {
				strictPill := ui.ButtonBase(c.Key("top-strict")).
					Row().
					AlignItems(ui.Center).
					Gap(6).
					Padding(5, 9).
					Radius(7).
					Background(colVioletBg).
					Border(1, colVioletBorder).
					Cursor(ui.CursorPointer).
					Label("严格模式").
					Tooltip("严格模式已启用，点击查看安全设置")
				if strictPill.Hovered() {
					strictPill.Background(ui.Hex("#251b43"))
				}
				strictPill.Transition(hoverTransition)
				strictPill.Children(func() {
					ui.Icon(c, icoLock).Size(12, 12).TextColor(colVioletBright)
					ui.Text(c, "严格模式").FontSize(11).FontWeight(600).TextColor(colViolet).SingleLine()
				}).OnClick(func() { a.goPage(pageSecurity) })
			} else {
				seamless := ui.ButtonBase(c.Key("top-seamless")).
					Row().
					AlignItems(ui.Center).
					Gap(6).
					Padding(5, 9).
					Radius(7).
					Background(colSurface).
					Border(1, colBorder).
					Cursor(ui.CursorPointer).
					Label("无感模式").
					Tooltip("无感模式（gb.token 已由安装器写入），点击查看安全设置")
				if seamless.Hovered() {
					seamless.Background(colSurfaceHover)
				}
				seamless.Transition(hoverTransition)
				seamless.Children(func() {
					ui.Icon(c, icoKey).Size(12, 12).TextColor(colTextSec)
					ui.Text(c, "无感模式").FontSize(11).FontWeight(600).TextColor(colTextSec).SingleLine()
				}).OnClick(func() { a.goPage(pageSecurity) })
			}

			// Armed / Paused switch: emerald when armed, neutral slate when paused.
			armed := snap.Armed
			pillBg := colEmeraldBg
			pillBord := colEmeraldBord
			pillFg := colEmeraldText
			label := "Armed"
			pillIcon := icoShield
			if !armed {
				pillBg = colSurfaceHover
				pillBord = colBorderStrong
				pillFg = colTextPrimary
				label = "Paused"
				pillIcon = icoPause
			}
			ui.Row(c.Key("top-armed")).
				Height(34).
				AlignItems(ui.Center).
				Gap(7).
				Padding(0, 10).
				Radius(8).
				Background(pillBg).
				Border(1, pillBord).
				Tooltip("Armed：按已配置策略放行请求；Paused：拒绝新的待处理请求，并保留运行中任务供手动取消").
				Children(func() {
					sw := ui.Switch(c.Key("top-armed-switch"), &armed).Label("Armed / Paused 总开关")
					if sw.Changed() {
						a.setArmed(armed)
					}
					ui.Icon(c, pillIcon).Size(12, 12).TextColor(pillFg)
					ui.Text(c, label).FontSize(11.5).FontWeight(700).TextColor(pillFg).SingleLine()
				})
		})
}

func (a *App) topCounter(c *ui.Context, key, label string, count int, accent, bg, fg ui.Color, onClick func()) {
	pill := ui.Row(c.Key(key)).
		AlignItems(ui.Center).
		Gap(6).
		Padding(4, 10).
		Radius(8).
		Background(colSurface).
		Border(1, colBorder).
		Cursor(ui.CursorPointer).
		Label(fmt.Sprintf("%s %d", label, count))
	if count > 0 {
		pill.Background(bg).BorderColor(accent)
	}
	if pill.Hovered() {
		pill.Background(colSurfaceHover)
	}
	pill.Transition(hoverTransition)
	pill.Children(func() {
		ui.Text(c, fmt.Sprint(count)).FontSize(13).FontWeight(700).Font("monospace").TextColor(accent).SingleLine()
		ui.Text(c, label).FontSize(11).FontWeight(500).TextColor(colTextSec).SingleLine()
	}).OnClick(onClick)
}

// renderPausedBanner is the neutral slate strip shown while the gateway is
// paused. Running work is what needs attention here, so its count stays amber.
func (a *App) renderPausedBanner(c *ui.Context, snap bridge.Snapshot) {
	active := snap.Running + snap.Queued
	ui.Row(c).
		Padding(8, a.vp.PadH+2).
		Gap(10).
		AlignItems(ui.Center).
		Background(colSurface).
		BorderWidth(0, 0, 1, 0).
		BorderColor(colBorderStrong).
		Children(func() {
			ui.Box(c).Size(22, 22).Radius(6).Background(colSurfaceHover).Border(1, colBorderStrong).
				AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Icon(c, icoPause).Size(12, 12).TextColor(colTextBody)
			})
			ui.Text(c, "网关已暂停（Paused）").FontSize(11.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
			if active > 0 {
				msg := fmt.Sprintf("仍有 %d 个运行中任务", snap.Running)
				if snap.Queued > 0 {
					msg += fmt.Sprintf("，另有 %d 个排队任务", snap.Queued)
				}
				ui.Text(c, msg).FontSize(11.5).FontWeight(600).TextColor(colAmberText).SingleLine()
				ui.Text(c, "· 新的请求将被拒绝").FontSize(11).TextColor(colTextMuted).SingleLine()
			} else {
				ui.Text(c, "新的请求将被拒绝，切换到 Armed 后恢复").FontSize(11.5).TextColor(colTextSec).SingleLine()
			}
			ui.Box(c).Grow(1)
			if active > 0 {
				iconActionBtn(c, "paused-view-running", icoTasks, "查看运行中任务", ghostBtnStyle(), "跳转到运行中任务并逐项取消", func() {
					a.goTasks(taskTabRunning)
				})
				if a.confirmKey == "cancel-running" {
					iconActionBtn(c, "paused-cancel-confirm", icoCheck, "确认取消全部", dangerBtnStyle(), "取消全部运行中/排队任务", func() {
						a.cancelAllRunning()
					})
					miniIconBtn(c, "paused-cancel-back", icoX, "返回", colTextSec, "返回", func() {
						a.confirmKey = ""
					})
				} else {
					iconActionBtn(c, "paused-cancel-all", icoBan, fmt.Sprintf("取消全部运行中 (%d)", active), dangerBtnStyle(), "暂停状态下的独立取消入口", func() {
						a.confirmKey = "cancel-running"
					})
				}
			} else {
				iconActionBtn(c, "paused-resume", icoPower, "启用 Armed", emeraldBtnStyle(), "恢复网关放行", func() {
					a.setArmed(true)
				})
			}
		})
}

func (a *App) renderSidebar(c *ui.Context, snap bridge.Snapshot) {
	activeJobs := snap.PendingReview + snap.Running + snap.Queued
	tasksAccent := colAccent
	if snap.PendingReview > 0 {
		tasksAccent = colAmber
	}
	width := float32(sidebarFullW)
	if a.vp.Rail {
		width = sidebarRailW
	}
	rail := a.vp.Rail
	ui.Column(c).
		Width(width).
		FillHeight().
		Background(colRail).
		BorderWidth(0, 1, 0, 0).
		BorderColor(colBorder).
		Children(func() {
			ui.Scroll(c.Key("sidebar-scroll")).
				Grow(1).
				Padding(12, 10).
				Gap(4).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					if !rail {
						sectionLabel(c, "工作台", "")
					}
					a.navItem(c, "nav-tasks", icoTasks, "任务与审批", activeJobs, a.page == pageTasks, tasksAccent, func() {
						a.goPage(pageTasks)
					})
					a.navItem(c, "nav-tools", icoWrench, "CLI 工具", len(snap.Tools), a.page == pageTools, colAccent, func() {
						a.goPage(pageTools)
					})
					a.navItem(c, "nav-mcp", icoPlug, "MCP 服务", len(snap.MCPServers), a.page == pageMCP, colVioletBright, func() {
						a.goPage(pageMCP)
					})
					if rail {
						ui.Box(c).Height(1).FillWidth().Background(colBorder).Margin(6, 2)
					} else {
						ui.Box(c).Height(8)
						sectionLabel(c, "配置与安全", "")
					}
					rootsCount := len(snap.Workspace.Roots)
					a.navItem(c, "nav-workspace", icoFolder, "工作区", rootsCount, a.page == pageWorkspace, colEmerald, func() {
						a.goPage(pageWorkspace)
					})
					a.navItem(c, "nav-security", icoShield, "安全设置", 0, a.page == pageSecurity, colVioletBright, func() {
						a.goPage(pageSecurity)
					})
					a.navItem(c, "nav-audit", icoScroll, "审计", 0, a.page == pageAudit, colAmber, func() {
						a.goPage(pageAudit)
					})
				})

			if rail {
				stateText := "Armed · 按策略放行"
				stateCol := colEmerald
				if !snap.Armed {
					stateText = "Paused · 拒绝新请求"
					stateCol = colAmber
				}
				ui.Column(c).
					Padding(10, 0).
					AlignItems(ui.Center).
					BorderWidth(1, 0, 0, 0).
					BorderColor(colBorder).
					Tooltip(stateText + "；关闭窗口将隐藏至系统托盘").
					Children(func() {
						ui.Box(c).Size(8, 8).Radius(999).Background(stateCol)
					})
				return
			}
			ui.Column(c).
				Padding(10, 12).
				Gap(4).
				BorderWidth(1, 0, 0, 0).
				BorderColor(colBorder).
				Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						ui.Box(c).Size(6, 6).Radius(999).Background(func() ui.Color {
							if snap.Armed {
								return colEmerald
							}
							return colAmber
						}())
						if snap.Armed {
							ui.Text(c, "Armed · 按策略放行").FontSize(10.5).TextColor(colEmeraldText).SingleLine()
						} else {
							ui.Text(c, "Paused · 拒绝新请求").FontSize(10.5).TextColor(colTextSec).SingleLine()
						}
					})
					ui.Text(c, "关闭窗口将隐藏至系统托盘").FontSize(10).TextColor(colTextMuted).SingleLine()
				})
		})
}

func (a *App) navItem(c *ui.Context, key string, icon *ui.SVG, label string, count int, active bool, dotColor ui.Color, onClick func()) {
	if a.vp.Rail {
		a.railNavItem(c, key, icon, label, count, active, dotColor, onClick)
		return
	}
	bg := ui.Transparent
	fg := colTextSec
	if active {
		bg = colSurfaceSel
		fg = colTextPrimary
	}
	row := ui.Row(c.Key(key)).
		AlignItems(ui.Center).
		Gap(9).
		Padding(8, 10).
		Radius(7).
		Background(bg).
		Cursor(ui.CursorPointer).
		Label(label)
	if active {
		row.Border(1, colAccentBorder)
	}
	if row.Hovered() && !active {
		row.Background(colSurface)
	}
	row.Transition(hoverTransition)
	row.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(14, 14).TextColor(func() ui.Color {
				if active {
					return dotColor
				}
				return colTextMuted
			}())
		}
		ui.Text(c, label).FontSize(12).FontWeight(func() int {
			if active {
				return 600
			}
			return 500
		}()).TextColor(fg).SingleLine().Grow(1)
		if count > 0 {
			pillBg := colSurface
			pillFg := colTextMuted
			if active || dotColor == colAmber {
				pillBg = colAccentBg
				pillFg = dotColor
			}
			ui.Box(c).Padding(1, 6).Radius(999).Background(pillBg).Children(func() {
				ui.Text(c, fmt.Sprint(count)).FontSize(10).Font("monospace").TextColor(pillFg).SingleLine()
			})
		}
	}).OnClick(onClick)
}

// railNavItem is the icon-only sidebar entry used in narrow windows: the
// label moves into the tooltip, the count becomes an underline marker.
func (a *App) railNavItem(c *ui.Context, key string, icon *ui.SVG, label string, count int, active bool, dotColor ui.Color, onClick func()) {
	tip := label
	if count > 0 {
		tip = fmt.Sprintf("%s · %d", label, count)
	}
	btn := ui.ButtonBase(c.Key(key)).
		Column().
		Height(40).
		FillWidth().
		AlignItems(ui.Center).
		Justify(ui.Center).
		Gap(3).
		Radius(8).
		Background(ui.Transparent).
		Cursor(ui.CursorPointer).
		Label(tip).
		Tooltip(tip)
	if active {
		btn.Background(colSurfaceSel).Border(1, colAccentBorder)
	} else if btn.Hovered() {
		btn.Background(colSurface)
	}
	btn.Transition(hoverTransition)
	btn.Children(func() {
		iconCol := colTextMuted
		if active {
			iconCol = dotColor
		}
		if icon != nil {
			ui.Icon(c, icon).Size(16, 16).TextColor(iconCol)
		}
		if count > 0 {
			ui.Box(c).Size(14, 2).Radius(999).Background(dotColor)
		} else if active {
			ui.Box(c).Size(14, 2).Radius(999).Background(colAccentBorder)
		}
	}).OnClick(onClick)
}
