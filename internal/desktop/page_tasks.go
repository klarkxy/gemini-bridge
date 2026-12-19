package desktop

import (
	"fmt"
	"math"
	"strings"
	"time"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func jobStatusLabel(status string) string {
	label, _, _, _ := jobBadgeStyle(status)
	return label
}

// jobActions derives the available UI actions strictly from the service DTO:
// approve is gated by Approveable, reject only applies to pending_review, and
// cancel by Cancellable. Terminal jobs never expose approve or rerun.
func jobActions(job bridge.JobDTO) (approve, reject, cancel bool) {
	return job.Approveable, job.Status == bridge.StatusPendingReview, job.Cancellable
}

func jobTabForTab(status string) int {
	switch status {
	case bridge.StatusPendingReview:
		return taskTabPending
	case bridge.StatusQueued, bridge.StatusRunning:
		return taskTabRunning
	default:
		return taskTabHistory
	}
}

func filterJobsByTab(jobs []bridge.JobDTO, tab int) []bridge.JobDTO {
	out := make([]bridge.JobDTO, 0, len(jobs))
	for _, j := range jobs {
		if jobTabForTab(j.Status) == tab {
			out = append(out, j)
		}
	}
	return out
}

type onboardingStep struct {
	Title       string
	Desc        string
	ActionLabel string
	Done        bool
	Action      func()
}

func (a *App) onboardingSteps(snap bridge.Snapshot) []onboardingStep {
	authorized := 0
	for _, t := range snap.Tools {
		for _, r := range t.Rules {
			if r.Policy == bridge.PolicyAllow || r.Policy == bridge.PolicyReview {
				authorized++
			}
		}
	}
	for _, srv := range snap.MCPServers {
		for _, tl := range srv.Tools {
			if tl.Policy == bridge.PolicyAllow || tl.Policy == bridge.PolicyReview {
				authorized++
			}
		}
	}
	hasTools := len(snap.Tools) > 0 || len(snap.MCPServers) > 0
	hasWorkspace := len(snap.Workspace.Roots) > 0 && snap.Workspace.Default != ""
	return []onboardingStep{
		{
			Title:       "安装客户端",
			Desc:        "将 gb.exe（及 gb.token）安装到受控目录，供调用方 Agent 使用",
			ActionLabel: "去安装",
			Done:        snap.Auth.ClientInstalled,
			Action:      func() { a.goPage(pageSecurity) },
		},
		{
			Title:       "设置工作区",
			Desc:        "添加允许的根目录并设定默认目录；未设置前默认拒绝",
			ActionLabel: "设置工作区",
			Done:        hasWorkspace,
			Action:      func() { a.goPage(pageWorkspace) },
		},
		{
			Title:       "添加工具",
			Desc:        "从 30 个内置预设或自定义绝对路径 exe 添加 CLI 工具 / MCP 服务",
			ActionLabel: "添加工具",
			Done:        hasTools,
			Action:      func() { a.goPage(pageTools) },
		},
		{
			Title:       "授权子命令",
			Desc:        "所有子命令默认 Deny；按需将具体叶子命令设为 Allow 或 Review",
			ActionLabel: "去授权",
			Done:        authorized > 0,
			Action:      func() { a.goPage(pageTools) },
		},
		{
			Title:       "开启 Armed",
			Desc:        "切换到 Armed 后网关才按策略处理请求；Paused 会拒绝新请求",
			ActionLabel: "启用 Armed",
			Done:        snap.Armed,
			Action:      func() { a.setArmed(true) },
		},
	}
}

func (a *App) renderTasksPage(c *ui.Context, snap bridge.Snapshot) {
	steps := a.onboardingSteps(snap)
	showGuide := snap.TotalJobs == 0
	if !showGuide {
		for _, s := range steps {
			if !s.Done {
				showGuide = true
				break
			}
		}
	}

	pendingList := filterJobsByTab(snap.Jobs, taskTabPending)
	runningList := filterJobsByTab(snap.Jobs, taskTabRunning)
	historyList := filterJobsByTab(snap.Jobs, taskTabHistory)
	var visible []bridge.JobDTO
	switch a.taskTab {
	case taskTabRunning:
		visible = runningList
	case taskTabHistory:
		visible = historyList
	default:
		visible = pendingList
	}
	if a.selectedJobID == "" && len(visible) > 0 {
		a.selectedJobID = visible[0].ID
		a.outputTab = 0
	}
	var selected *bridge.JobDTO
	for i := range snap.Jobs {
		if snap.Jobs[i].ID == a.selectedJobID {
			j := snap.Jobs[i]
			selected = &j
			break
		}
	}
	if selected == nil && a.selectedJobID != "" && a.svc != nil {
		if j, err := a.svc.GetJob(a.selectedJobID); err == nil {
			selected = &j
		}
	}

	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "任务与审批", "所有请求由确定性策略引擎判定；待审批任务可批准、拒绝或取消，终态不可重跑", nil)
		if showGuide {
			a.renderOnboarding(c, steps, a.guideIsCollapsed(snap))
		}
		ui.Split(c.Key("split-tasks"), &a.taskListWidth,
			func() {
				a.renderJobList(c, pendingList, runningList, historyList, visible)
			},
			func() {
				if selected == nil {
					ui.Column(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						if a.selectedJobID != "" {
							ui.Column(c).Padding(28, 20).Gap(10).Radius(12).Background(colSurface).Border(1, colBorder).MaxWidth(460).Children(func() {
								ui.Icon(c, icoAlert).Size(22, 22).TextColor(colAmber)
								ui.Text(c, "任务不存在或结果已过期").FontSize(13).FontWeight(600).TextColor(colTextBody)
								ui.Text(c, "输出与任务结果仅在服务进程存活期间保留（TTL / 200 条上限），重启或淘汰后无法回查，也不会自动重执行。").
									FontSize(11.5).TextColor(colTextMuted).TextAlign(ui.Center)
								ui.Text(c, a.selectedJobID).FontSize(11).Font("monospace").TextColor(colTextSec).Selectable()
								miniIconBtn(c, "expired-copy-id", icoCopy, "复制 job_id", colAccent, "复制任务 ID", func() {
									c.WriteClipboard(a.selectedJobID)
									c.Toast("已复制 job_id")
								})
							})
						} else {
							emptyState(c, icoTasks, "选择一个任务查看详情", "任务在待审批、运行与历史视图之间流转；点击左侧列表查看输出与操作", "", nil)
						}
					})
				} else {
					a.renderJobDetail(c, snap, *selected)
				}
			},
		).SplitLimits(a.splitLimits(
			ui.SplitLimits{FirstMin: 300, FirstMax: 560, SecondMin: 460},
			ui.SplitLimits{FirstMin: 240, FirstMax: 380, SecondMin: 380},
		)).SplitReset(390).Grow(1).FillWidth()
	})
}

// guideIsCollapsed reports whether the onboarding guide is folded to its
// header. Until the user touches it, the guide folds itself as soon as there
// are jobs to work on, so it never pushes the task list out of view.
func (a *App) guideIsCollapsed(snap bridge.Snapshot) bool {
	if a.guideTouched {
		return a.guideCollapsed
	}
	return snap.TotalJobs > 0
}

// onboardingColumns fits as many step cards per row as keep each card
// readable, and returns the card width that fills the row exactly. The width
// is rounded down so a full row never overflows by a fraction of a DIP.
func onboardingColumns(inner float32) (int, float32) {
	const gap = 9
	const minCard = 172
	n := 5
	for n > 1 && (inner-gap*float32(n-1))/float32(n) < minCard {
		n--
	}
	return n, float32(math.Floor(float64((inner - gap*float32(n-1)) / float32(n))))
}

func (a *App) renderOnboarding(c *ui.Context, steps []onboardingStep, collapsed bool) {
	doneCount := 0
	activeIdx := -1
	for i, s := range steps {
		if s.Done {
			doneCount++
		} else if activeIdx < 0 {
			activeIdx = i
		}
	}
	ui.Column(c).
		Padding(12, 14).
		Gap(10).
		Radius(12).
		Background(colSurface).
		Border(1, colBorder).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, icoSparkles).Size(14, 14).TextColor(colAccent)
				ui.Text(c, "首次使用引导").FontSize(12.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
				ui.Text(c, fmt.Sprintf("%d / %d 步已完成", doneCount, len(steps))).FontSize(11).Font("monospace").TextColor(colTextSec).SingleLine()
				// Progress track.
				track := float32(64)
				ui.Box(c).Width(track).Height(4).Radius(999).Background(colCodeBg).Children(func() {
					if doneCount > 0 {
						ui.Box(c).Width(track * float32(doneCount) / float32(len(steps))).Height(4).Radius(999).Background(colEmeraldSolid)
					}
				})
				ui.Box(c).Grow(1)
				if !a.vp.Compact {
					hintText(c, "默认 Fail-Closed：未完成配置前网关不会放行任何请求", 10.5, colTextMuted)
				}
				toggleIcon, toggleLabel := icoChevronDown, "收起"
				if collapsed {
					toggleIcon, toggleLabel = icoChevronRight, "展开引导"
				}
				miniIconBtn(c, "onb-toggle", toggleIcon, toggleLabel, colTextSec, "收起或展开首次使用引导", func() {
					a.guideTouched = true
					a.guideCollapsed = !collapsed
				})
			})
			if collapsed {
				return
			}
			if a.vp.Compact {
				a.renderOnboardingStepper(c, steps, activeIdx)
			} else {
				a.renderOnboardingCards(c, steps, activeIdx)
			}
		})
}

// renderOnboardingCards is the roomy form: one card per step, sized so a row
// always fills the content width exactly.
func (a *App) renderOnboardingCards(c *ui.Context, steps []onboardingStep, activeIdx int) {
	const gap = 9
	// Card padding (14×2) plus the card's own 1px border on each side.
	_, cardW := onboardingColumns(a.vp.ContentW - 30)
	ui.Row(c).Gap(gap).Wrap().Children(func() {
		for i, step := range steps {
			i, step := i, step
			active := i == activeIdx
			bg := colCodeBg
			bord := colBorder
			if step.Done {
				bord = colEmeraldBord
			} else if active {
				bg = colSurfaceSel
				bord = colAccent
			}
			ui.Column(c.Key(fmt.Sprintf("onb-%d", i))).
				Width(cardW).
				Padding(9, 10).
				Gap(5).
				Radius(9).
				Background(bg).
				Border(1, bord).
				Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
						if step.Done {
							ui.Box(c).Size(18, 18).Radius(999).Background(colEmeraldBg).Border(1, colEmeraldBord).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								ui.Icon(c, icoCheck).Size(10, 10).TextColor(colEmerald)
							})
						} else {
							ui.Box(c).Size(18, 18).Radius(999).Background(colSurface).Border(1, colBorderStrong).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								ui.Text(c, fmt.Sprint(i+1)).FontSize(10).FontWeight(700).Font("monospace").TextColor(colTextSec).SingleLine()
							})
						}
						ui.Text(c, step.Title).FontSize(11.5).FontWeight(600).TextColor(colTextPrimary).SingleLine()
					})
					ui.Text(c, step.Desc).FontSize(10.5).LineHeight(1.35).TextColor(colTextMuted)
					if !step.Done && step.Action != nil {
						miniIconBtn(c, fmt.Sprintf("onb-action-%d", i), icoChevronRight, step.ActionLabel, colAccent, "", func() {
							if step.Action != nil {
								step.Action()
							}
						})
					}
				})
		}
	})
}

// renderOnboardingStepper is the compact form used in small windows: all five
// steps on one line, with only the active step explained underneath.
func (a *App) renderOnboardingStepper(c *ui.Context, steps []onboardingStep, activeIdx int) {
	ui.Column(c).Gap(8).Children(func() {
		ui.Row(c).Gap(5).Children(func() {
			for i, step := range steps {
				i, step := i, step
				active := i == activeIdx
				bg := colCodeBg
				bord := colBorder
				if step.Done {
					bord = colEmeraldBord
				} else if active {
					bg = colSurfaceSel
					bord = colAccent
				}
				ui.Row(c.Key(fmt.Sprintf("onb-step-%d", i))).
					Grow(1).
					MinWidth(0).
					AlignItems(ui.Center).
					Gap(6).
					Padding(6, 8).
					Radius(8).
					Background(bg).
					Border(1, bord).
					Children(func() {
						if step.Done {
							ui.Icon(c, icoCheck).Size(12, 12).TextColor(colEmerald)
						} else {
							ui.Text(c, fmt.Sprint(i+1)).FontSize(10.5).FontWeight(700).Font("monospace").
								TextColor(func() ui.Color {
									if active {
										return colAccent
									}
									return colTextMuted
								}()).SingleLine()
						}
						title := ui.Text(c, step.Title).FontSize(11).FontWeight(600).
							TextColor(func() ui.Color {
								switch {
								case step.Done:
									return colEmeraldText
								case active:
									return colTextPrimary
								default:
									return colTextMuted
								}
							}()).SingleLine().Shrink(1).MinWidth(0)
						if title.Truncated() {
							title.Tooltip(step.Title + "：" + step.Desc)
						}
					})
			}
		})
		if activeIdx >= 0 {
			step := steps[activeIdx]
			ui.Row(c).AlignItems(ui.Center).Gap(10).Children(func() {
				ui.Text(c, step.Desc).FontSize(11).LineHeight(1.35).TextColor(colTextSec).Grow(1).MaxLines(2)
				if step.Action != nil {
					miniIconBtn(c, "onb-action-active", icoChevronRight, step.ActionLabel, colAccent, "", func() {
						if step.Action != nil {
							step.Action()
						}
					})
				}
			})
		} else {
			ui.Text(c, "全部步骤已完成，网关按已授权的策略放行请求。").FontSize(11).TextColor(colEmeraldText)
		}
	})
}

func (a *App) renderJobList(c *ui.Context, pending, running, history, visible []bridge.JobDTO) {
	ui.Column(c).
		Fill().
		Background(colSurface).
		Border(1, colBorder).
		Radius(10).
		Clip().
		Children(func() {
			idx := a.taskTab
			tabs := ui.Tabs(c.Key("task-tabs"), &idx,
				fmt.Sprintf("待审批 (%d)", len(pending)),
				fmt.Sprintf("运行中 (%d)", len(running)),
				fmt.Sprintf("历史 (%d)", len(history)),
			).Label("任务视图")
			if tabs.Changed() && idx != a.taskTab {
				a.taskTab = idx
				a.selectedJobID = ""
				a.outputTab = 0
				a.confirmKey = ""
			}
			ui.Row(c).Padding(10, 12).Gap(6).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(colBorder).Children(func() {
				if a.taskTab == taskTabPending {
					ui.Text(c, "批准前会再次校验策略、工作区、程序身份与 Armed 状态").FontSize(10.5).TextColor(colTextMuted).Grow(1)
				} else if a.taskTab == taskTabRunning {
					ui.Text(c, "运行中/排队任务的取消入口（Paused 状态下仍可独立取消）").FontSize(10.5).TextColor(colTextMuted).Grow(1)
				} else {
					ui.Text(c, "历史任务仅保留近期记录，终态不可二次批准或重跑").FontSize(10.5).TextColor(colTextMuted).Grow(1)
				}
			})

			ui.Scroll(c.Key("job-list-scroll")).
				Grow(1).
				Padding(10).
				Gap(8).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					if len(visible) == 0 {
						title := "暂无待审批任务"
						sub := "当调用方请求命中 Review 策略时，任务会出现在这里等待人工审批"
						switch a.taskTab {
						case taskTabRunning:
							title = "没有运行中或排队中的任务"
							sub = "任务批准后进入队列并按会话 FIFO 串行执行"
						case taskTabHistory:
							title = "暂无历史任务"
							sub = "已完成、失败、超时、拒绝、取消或过期的任务会保留在这里"
						}
						ui.Column(c).Padding(24, 14).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icoLayers).Size(22, 22).TextColor(colTextMuted)
							ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(colTextBody)
							ui.Text(c, sub).FontSize(11).TextColor(colTextMuted).TextAlign(ui.Center)
						})
						return
					}
					for _, job := range visible {
						job := job
						a.renderJobCard(c, job)
					}
				})
		})
}

func (a *App) renderJobCard(c *ui.Context, job bridge.JobDTO) {
	selected := job.ID == a.selectedJobID
	bg := colSurface
	borderCol := colBorder
	if selected {
		bg = colSurfaceSel
		borderCol = colAccent
	}
	card := ui.Row(c.Key("job-card-"+job.ID)).
		Radius(9).
		Background(bg).
		Border(1, borderCol).
		Clip().
		Cursor(ui.CursorPointer)
	if card.Pressed() {
		card.Background(colSurfaceSel)
	} else if card.Hovered() && !selected {
		card.Background(colSurfaceHover).BorderColor(colBorderStrong)
	}
	card.Transition(cardTransition)
	card.Children(func() {
		ui.Box(c).Width(3).FillHeight().Background(jobStripeColor(job.Status))
		ui.Column(c).Padding(9, 11).Gap(5).Grow(1).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				jobStatusPill(c, job.Status)
				tinyBadge(c, strings.ToUpper(defaultStr(job.Kind, "cli")), colSurface, colTextMuted)
				ui.Box(c).Grow(1)
				ui.Text(c, fmtTimeShort(job.CreatedAt)).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
			})
			name := jobDisplayName(job)
			nameText := ui.Text(c, name).FontSize(12).FontWeight(600).TextColor(colTextPrimary).MaxLines(1)
			if nameText.Truncated() {
				nameText.Tooltip(name)
			}
			preview := jobPreviewLine(job)
			prevText := ui.Text(c, preview).FontSize(10.5).Font("monospace").TextColor(colTextSec).MaxLines(1)
			if prevText.Truncated() {
				prevText.Tooltip(preview)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, job.ID).FontSize(10).Font("monospace").TextColor(colTextMuted).SingleLine().Grow(1)
				if job.Session != "" {
					sessionTag(c, job.Session)
				}
			})
			// Inline actions strictly follow JobDTO.Approveable / Cancellable.
			approve, reject, cancel := jobActions(job)
			if approve || reject || cancel {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					if approve {
						busy := a.isBusy("job:approve:"+job.ID) || a.isBusy("job:reject:"+job.ID)
						miniBtn(c, "card-approve-"+job.ID, icoPlay, "批准", colEmerald, "批准并执行此任务", busy, busy, func() {
							a.approveJob(job.ID)
						})
						miniBtn(c, "card-reject-"+job.ID, icoX, "拒绝", colDanger, "拒绝此任务", busy, busy, func() {
							a.rejectJob(job.ID)
						})
					}
					if cancel {
						busy := a.isBusy("job:cancel:" + job.ID)
						miniBtn(c, "card-cancel-"+job.ID, icoBan, "取消", colTextSec, "取消此任务（若正在运行将终止进程树）", busy, busy, func() {
							a.cancelJob(job.ID)
						})
					}
				})
			}
		})
	}).OnClick(func() {
		if a.selectedJobID != job.ID {
			a.selectedJobID = job.ID
			a.outputTab = 0
		}
	})
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func jobPreviewLine(job bridge.JobDTO) string {
	if job.Kind == "mcp" {
		body := strings.TrimSpace(string(job.Arguments))
		if body == "" {
			return job.Server + " → " + job.MCPTool
		}
		if len(body) > 160 {
			body = body[:160] + "…"
		}
		return body
	}
	if len(job.Argv) == 0 {
		return job.Tool
	}
	return job.Tool + " " + strings.Join(job.Argv, " ")
}

func (a *App) renderJobDetail(c *ui.Context, snap bridge.Snapshot, job bridge.JobDTO) {
	cache := a.pullJobOutput(job)
	if job.Status == bridge.StatusQueued || job.Status == bridge.StatusRunning {
		c.After(250 * time.Millisecond)
	} else if cache.HasMore {
		c.After(100 * time.Millisecond)
	}

	ui.Scroll(c.Key("job-detail-scroll")).
		Fill().
		Padding(2, 2).
		Gap(12).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
		Children(func() {
			// ── Header card ─────────────────────────────────────────────
			ui.Column(c).
				Padding(func() []float32 {
					if a.vp.Compact {
						return []float32{11, 13}
					}
					return []float32{14, 15}
				}()...).
				Gap(func() float32 {
					if a.vp.Compact {
						return 8
					}
					return 10
				}()).
				Radius(12).
				Background(colSurface).
				Border(1, colBorder).
				Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						jobStatusPill(c, job.Status)
						tinyBadge(c, strings.ToUpper(defaultStr(job.Kind, "cli")), colCodeBg, colAccent)
						idBtn := ui.ButtonBase(c.Key("detail-copy-id")).
							Row().
							AlignItems(ui.Center).
							Gap(5).
							Padding(3, 6).
							Radius(6).
							Cursor(ui.CursorPointer).
							Tooltip("点击复制完整 job_id")
						if idBtn.Hovered() {
							idBtn.Background(colSurfaceHover)
						}
						idBtn.Transition(hoverTransition)
						idBtn.Children(func() {
							ui.Icon(c, icoCopy).Size(11, 11).TextColor(colTextSec)
							ui.Text(c, job.ID).FontSize(11.5).Font("monospace").FontWeight(600).TextColor(colTextPrimary).SingleLine()
						}).OnClick(func() {
							c.WriteClipboard(job.ID)
							c.Toast("已复制 job_id：" + job.ID)
						})
						ui.Box(c).Grow(1)
						if !a.vp.Compact {
							a.renderJobActions(c, job)
						} else if job.Terminal {
							terminalBadge(c)
						}
					})
					// In compact windows the actions get their own row so the
					// approve button is never pushed off the right edge.
					if a.vp.Compact {
						if approve, reject, cancel := jobActions(job); approve || reject || cancel {
							ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
								a.renderJobActions(c, job)
							})
						}
					}

					// Recall commands
					ui.Row(c).AlignItems(ui.Center).Gap(6).Wrap().Children(func() {
						ui.Text(c, "回查命令").FontSize(10).FontWeight(600).TextColor(colTextMuted).SingleLine()
						miniIconBtn(c, "detail-copy-wait", icoCopy, "gb job wait "+job.ID, colAccent, "复制等待命令（仅按原 job_id 查询，不重放）", func() {
							c.WriteClipboard("gb job wait " + job.ID)
							c.Toast("已复制：gb job wait " + job.ID)
						})
						miniIconBtn(c, "detail-copy-status", icoCopy, "gb job status "+job.ID, colTextBody, "复制状态查询命令", func() {
							c.WriteClipboard("gb job status " + job.ID)
							c.Toast("已复制：gb job status " + job.ID)
						})
					})

					ui.Text(c, jobDisplayName(job)).FontSize(14).FontWeight(700).TextColor(colTextPrimary)

					if job.Reason != "" {
						ui.Text(c, job.Reason).FontSize(11.5).TextColor(colTextSec)
					}

					if job.ReviewDeadline != "" && job.Status == bridge.StatusPendingReview {
						infoBanner(c, colAmberBg, colAmberBorder, colAmberText, icoClock, "审批截止时间："+fmtTime(job.ReviewDeadline)+"（超时自动过期，不会执行）")
					}

					// Meta chips
					ui.Row(c).Gap(7).Wrap().Children(func() {
						if job.Kind == "mcp" {
							metaChip(c, "detail-mcp", "MCP", job.Server+"."+job.MCPTool, colViolet, nil)
						} else {
							pathStr := job.Tool
							if len(job.MatchedPath) > 0 {
								pathStr = job.Tool + " " + strings.Join(job.MatchedPath, " ")
							}
							metaChip(c, "detail-tool", "TOOL", pathStr, colAccent, nil)
						}
						if job.Policy != "" {
							metaChip(c, "detail-policy", "策略", strings.ToUpper(job.Policy), colTextPrimary, nil)
						}
						metaChip(c, "detail-created", "创建", fmtTime(job.CreatedAt), colTextSec, nil)
						if a.vp.Compact {
							// Compact: one chip for the run window instead of three.
							if job.StartedAt != "" {
								end := fmtTimeShort(job.FinishedAt)
								if end == "" {
									end = "运行中"
								}
								metaChip(c, "detail-run", "运行", fmt.Sprintf("%s → %s · %d ms", fmtTimeShort(job.StartedAt), end, job.DurationMs), colTextSec, nil)
							}
						} else {
							if job.StartedAt != "" {
								metaChip(c, "detail-started", "开始", fmtTime(job.StartedAt), colTextSec, nil)
							}
							if job.FinishedAt != "" {
								metaChip(c, "detail-finished", "结束", fmtTime(job.FinishedAt), colTextSec, nil)
							}
							if job.StartedAt != "" {
								metaChip(c, "detail-duration", "耗时", fmt.Sprintf("%d ms", job.DurationMs), colTextPrimary, nil)
							}
						}
						if job.ExitCode != nil {
							exitCol := colDanger
							if *job.ExitCode == 0 {
								exitCol = colEmerald
							}
							metaChip(c, "detail-exit", "退出码", fmt.Sprintf("%d", *job.ExitCode), exitCol, nil)
						}
						if job.ErrorCode != "" {
							metaChip(c, "detail-errcode", "错误码", job.ErrorCode, colDanger, nil)
						}
						if job.Cwd != "" {
							cwd := job.Cwd
							metaChip(c, "detail-cwd", "CWD", cwd, colTextBody, func() {
								c.WriteClipboard(cwd)
								c.Toast("已复制工作目录")
							})
						}
						if job.Session != "" {
							metaChip(c, "detail-session", "会话", job.Session, colTealText, nil)
						}
					})

					if job.Error != "" {
						ui.Row(c).
							Padding(9, 11).
							Gap(8).
							AlignItems(ui.Center).
							Radius(8).
							Background(colDangerBg).
							Border(1, colDangerBorder).
							Children(func() {
								ui.Icon(c, icoAlert).Size(14, 14).TextColor(colDanger)
								ui.Text(c, job.Error).FontSize(11.5).TextColor(colDangerText).Selectable().Grow(1)
							})
					}
				})

			// ── Truncation notice ──────────────────────────────────────
			// A job-level notice directly under the header, so it is visible
			// without scrolling down to the output block.
			if cache.Truncated || job.Truncated {
				limitKB := snap.Limits.OutputBytesPerJob / 1024
				msg := fmt.Sprintf("输出已截断：仅保留最近部分（单任务上限 %d KB）。回查分页请使用 gb job wait / gb job status。", limitKB)
				if cache.GapReset {
					msg = fmt.Sprintf("早期输出已从缓冲区淘汰（当前从偏移 %d 开始展示）；%s", cache.AvailableFrom, msg)
				}
				infoBanner(c, colAmberBg, colAmberBorder, colAmberText, icoAlert, msg)
			}

			// ── Request block ──────────────────────────────────────────
			if job.Kind == "mcp" {
				title := "MCP CALL"
				subtitle := job.Server + "." + job.MCPTool
				body := prettyJSON(job.Arguments)
				if body == "" {
					body = "(无参数)"
				}
				codeBlockCard(c, "detail-request", title, subtitle, body, colVioletBright, colBorder, colCodeBg, ui.Hex("#ddd6fe"), 200, func() {
					c.WriteClipboard(body)
					c.Toast("已复制 MCP 参数")
				})
			} else {
				argvStr := job.Tool + " " + strings.Join(job.Argv, " ")
				if len(job.Argv) == 0 {
					argvStr = job.Tool
				}
				codeBlockCard(c, "detail-request", "ARGV", strings.Join(job.MatchedPath, " "), argvStr, colAccent, colBorder, colCodeBg, ui.Hex("#bae6fd"), 160, func() {
					c.WriteClipboard(argvStr)
					c.Toast("已复制参数")
				})
			}

			if len(job.Structured) > 0 {
				codeBlockCard(c, "detail-structured", "STRUCTURED", "JSON", prettyJSON(job.Structured), colEmerald, colBorder, colCodeBg, colEmeraldText, 200, func() {
					c.WriteClipboard(prettyJSON(job.Structured))
					c.Toast("已复制结构化结果")
				})
			}

			// ── Output block ───────────────────────────────────────────
			a.renderJobOutput(c, snap, job, cache)
		})
}

func (a *App) renderJobActions(c *ui.Context, job bridge.JobDTO) {
	approve, reject, cancel := jobActions(job)
	if approve {
		busy := a.isBusy("job:approve:"+job.ID) || a.isBusy("job:reject:"+job.ID)
		actionBtn(c, "detail-approve", icoPlay, "批准并执行", emeraldBtnStyle(), "批准后再次校验策略与状态；不可重复批准", busy, busy, func() {
			a.approveJob(job.ID)
		})
	}
	if reject {
		busy := a.isBusy("job:approve:"+job.ID) || a.isBusy("job:reject:"+job.ID)
		actionBtn(c, "detail-reject", icoX, "拒绝", dangerBtnStyle(), "拒绝此任务并返回错误给调用方", busy, busy, func() {
			a.rejectJob(job.ID)
		})
	}
	if cancel {
		busy := a.isBusy("job:cancel:" + job.ID)
		actionBtn(c, "detail-cancel", icoBan, "取消任务", ghostBtnStyle(), "取消任务并终止进程树", busy, busy, func() {
			a.cancelJob(job.ID)
		})
	}
	if job.Terminal && !a.vp.Compact {
		terminalBadge(c)
	}
}

// terminalBadge marks a finished job: there is nothing left to approve or rerun.
func terminalBadge(c *ui.Context) {
	ui.Row(c).
		AlignItems(ui.Center).
		Gap(5).
		Padding(4, 9).
		Radius(999).
		Background(colSurface).
		Border(1, colBorderStrong).
		Children(func() {
			ui.Icon(c, icoBan).Size(11, 11).TextColor(colTextMuted)
			ui.Text(c, "终态 · 不可再次批准或重跑").FontSize(10.5).FontWeight(600).TextColor(colTextSec).SingleLine()
		})
}

func (a *App) renderJobOutput(c *ui.Context, snap bridge.Snapshot, job bridge.JobDTO, cache *jobOutputCache) {
	stdout := cache.Stdout.String()
	stderr := cache.Stderr.String()
	activeBody := stdout
	if a.outputTab == 1 {
		activeBody = stderr
	}

	ui.Column(c).
		Radius(10).
		Background(colCodeBg).
		Border(1, colBorder).
		Clip().
		Children(func() {
			// Header
			ui.Row(c).
				Padding(8, 12).
				Gap(8).
				AlignItems(ui.Center).
				Background(colCodeHeader).
				BorderWidth(0, 0, 1, 0).
				BorderColor(colBorder).
				Children(func() {
					ui.Box(c).Size(7, 7).Radius(999).Background(func() ui.Color {
						if job.Terminal {
							return colTextMuted
						}
						return colAccent
					}())
					ui.Text(c, "OUTPUT").FontSize(11).FontWeight(700).TextColor(colAccent).SingleLine()
					if !job.Terminal && job.Status != bridge.StatusPendingReview {
						ui.Spinner(c).Size(11, 11).TextColor(colAccent)
						ui.Text(c, "实时刷新中").FontSize(10).TextColor(colTextMuted).SingleLine()
					}
					if cache.Truncated || job.Truncated {
						tinyBadge(c, "已截断", colAmberBg, colAmberText)
					}
					if cache.Encoding == "base64" {
						tinyBadge(c, "非 UTF-8 · base64 已解码", colVioletBg, colViolet)
					}
					ui.Box(c).Grow(1)
					ui.Text(c, fmt.Sprintf("offset %d → %d", job.OutputStart, job.OutputEnd)).FontSize(10).Font("monospace").TextColor(colTextMuted).SingleLine()
				})

			// Tabs + copy
			ui.Row(c).Padding(7, 10).Gap(6).AlignItems(ui.Center).Background(colCodeBg).BorderWidth(0, 0, 1, 0).BorderColor(colBorder).Children(func() {
				a.outputTabBtn(c, "out-tab-stdout", "STDOUT", len(stdout), 0, colEmerald)
				a.outputTabBtn(c, "out-tab-stderr", "STDERR", len(stderr), 1, colDanger)
				ui.Box(c).Grow(1)
				if a.outputTab == 0 && len(stdout) > 0 {
					miniIconBtn(c, "out-copy-stdout", icoCopy, "复制", colTextSec, "复制 STDOUT", func() {
						c.WriteClipboard(stdout)
						c.Toast("已复制 STDOUT")
					})
				}
				if a.outputTab == 1 && len(stderr) > 0 {
					miniIconBtn(c, "out-copy-stderr", icoCopy, "复制", colTextSec, "复制 STDERR", func() {
						c.WriteClipboard(stderr)
						c.Toast("已复制 STDERR")
					})
				}
			})

			// Body
			if cache.LastError != "" {
				ui.Row(c).Padding(12, 14).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icoAlert).Size(13, 13).TextColor(colDanger)
					ui.Text(c, cache.LastError).FontSize(11.5).TextColor(colDangerText).Grow(1)
				})
				return
			}

			body := activeBody
			placeholder := ""
			if body == "" {
				switch {
				case job.Status == bridge.StatusPendingReview:
					placeholder = "(等待审批，尚未执行)"
				case !job.Terminal:
					placeholder = "(等待输出…)"
				case a.outputTab == 1:
					placeholder = "(无标准错误输出)"
				default:
					placeholder = "(无标准输出)"
				}
			}
			display := body
			const uiTailLimit = 64 * 1024
			if len(display) > uiTailLimit {
				display = "…（界面仅展示最近 64 KB，完整缓冲可用 gb job wait 获取）…\n" + display[len(display)-uiTailLimit:]
			}
			ui.Scroll(c.Key("job-output-scroll-"+job.ID)).
				MaxHeight(360).
				MinHeight(120).
				Padding(12, 14).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					if body == "" {
						ui.Text(c, placeholder).FontSize(12).Font("monospace").TextColor(colTextMuted)
					} else {
						ui.Text(c, display).FontSize(12).LineHeight(1.45).Font("monospace").TextColor(colTextPrimary).Selectable()
					}
				})
		})
}

func (a *App) outputTabBtn(c *ui.Context, key, label string, byteLen int, idx int, accent ui.Color) {
	active := a.outputTab == idx
	bg := ui.Transparent
	fg := colTextSec
	if active {
		bg = colSurfaceSel
		fg = colTextPrimary
	}
	btn := ui.ButtonBase(c.Key(key)).
		Row().
		AlignItems(ui.Center).
		Gap(6).
		Padding(4, 9).
		Radius(6).
		Background(bg).
		Cursor(ui.CursorPointer)
	if btn.Hovered() && !active {
		btn.Background(colSurface)
	}
	btn.Transition(hoverTransition)
	btn.Children(func() {
		if active {
			ui.Box(c).Size(6, 6).Radius(999).Background(accent)
		}
		ui.Text(c, label).FontSize(11).FontWeight(600).TextColor(fg).SingleLine()
		if byteLen > 0 {
			ui.Text(c, fmt.Sprintf("%d B", byteLen)).FontSize(9.5).Font("monospace").TextColor(colTextMuted).SingleLine()
		}
	}).OnClick(func() {
		a.outputTab = idx
	})
}

// pullJobOutput incrementally fetches new output pages for the job.
func (a *App) pullJobOutput(job bridge.JobDTO) *jobOutputCache {
	if a.jobOutputs == nil {
		a.jobOutputs = map[string]*jobOutputCache{}
	}
	if len(a.jobOutputs) > 24 {
		for id, other := range a.jobOutputs {
			if id != job.ID && other.Terminal && other.Loaded {
				delete(a.jobOutputs, id)
			}
		}
	}
	cache := a.jobOutputs[job.ID]
	if cache == nil {
		cache = &jobOutputCache{ID: job.ID}
		a.jobOutputs[job.ID] = cache
	}
	if cache.Loaded && cache.Terminal && cache.Status == job.Status && !cache.HasMore {
		return cache
	}
	if a.svc == nil {
		return cache
	}
	offset := cache.NextOffset
	if !cache.Loaded {
		offset = 0
	}
	for page := 0; page < 64; page++ {
		out, err := a.svc.GetJobOutput(job.ID, offset, bridge.OutputPageSize)
		if err != nil {
			cache.Loaded = true
			cache.LastError = friendlyError(err)
			cache.HasMore = false
			break
		}
		cache.LastError = ""
		cache.Loaded = true
		cache.Status = out.Status
		cache.Terminal = out.Terminal
		cache.Encoding = out.Encoding
		if out.Truncated {
			cache.Truncated = true
		}
		if out.Offset < out.AvailableFrom {
			// Earlier bytes were evicted: reset the accumulated view.
			cache.reset()
			cache.Truncated = true
			cache.GapReset = true
		}
		stdout, stderr := out.Stdout, out.Stderr
		if out.Encoding == "base64" {
			rawOut, rawErr := bridge.DecodeOutput(out.Stdout, out.Stderr, out.Encoding)
			stdout = strings.ToValidUTF8(string(rawOut), "\uFFFD")
			stderr = strings.ToValidUTF8(string(rawErr), "\uFFFD")
		}
		cache.Stdout.WriteString(stdout)
		cache.Stderr.WriteString(stderr)
		cache.AvailableFrom = out.AvailableFrom
		cache.NextOffset = out.NextOffset
		cache.HasMore = out.HasMore
		offset = out.NextOffset
		if !out.HasMore {
			break
		}
	}
	return cache
}
