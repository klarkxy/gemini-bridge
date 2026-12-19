package desktop

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderModals(c *ui.Context, snap bridge.Snapshot) {
	a.renderToolAddModal(c)
	a.renderManualCommandModal(c)
	a.renderMCPAddModal(c)
	a.renderTokenModal(c)
}

// modalShell renders the shared dialog chrome (header + body) around fn.
func modalShell(c *ui.Context, key string, open *bool, title, subtitle string, icon *ui.SVG, accentBg, accentBorder, accentFg ui.Color, width float32, onClose func(), body func()) {
	ui.DialogBase(c.Key(key), open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(4, 7, 13, 0.76))
		panel.
			Width(width).
			MaxWidthPercent(94).
			MaxHeightPercent(94).
			Radius(14).
			Background(colHeader).
			Border(1, colBorderStrong).
			Shadow(0, 24, 56, 0, ui.RGBA(0, 0, 0, 0.7)).
			Clip().
			Transition(modalTransition).
			Children(func() {
				ui.Row(c).
					Padding(15, 18).
					Gap(11).
					AlignItems(ui.Center).
					Background(colSurface).
					BorderWidth(0, 0, 1, 0).
					BorderColor(colBorder).
					Children(func() {
						ui.Box(c).
							Size(34, 34).
							Radius(10).
							Background(accentBg).
							Border(1, accentBorder).
							AlignItems(ui.Center).
							Justify(ui.Center).
							Children(func() {
								ui.Icon(c, icon).Size(17, 17).TextColor(accentFg)
							})
						ui.Column(c).Gap(2).Grow(1).Children(func() {
							ui.Text(c, title).FontSize(14.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
							if subtitle != "" {
								ui.Text(c, subtitle).FontSize(11).TextColor(colTextSec)
							}
						})
						closeBtn := ui.ButtonBase(c.Key(key+"-close")).
							Size(28, 28).
							Radius(7).
							AlignItems(ui.Center).
							Justify(ui.Center).
							Label("关闭").
							Tooltip("关闭 (Esc)").
							Cursor(ui.CursorPointer)
						if closeBtn.Hovered() {
							closeBtn.Background(colSurfaceHover)
						}
						closeBtn.Transition(hoverTransition)
						closeBtn.Children(func() {
							ui.Icon(c, icoX).Size(15, 15).TextColor(colTextSec)
						}).OnClick(onClose)
					})
				body()
			})
	})
}

// ── Tool add modal ──────────────────────────────────────────────────────

func (a *App) renderToolAddModal(c *ui.Context) {
	if !a.toolModalOpen {
		return
	}
	open := a.toolModalOpen
	modalShell(c, "tool-add-modal", &open, "添加 CLI 工具", "从内置预设目录选择（30 个）或指定自定义绝对路径 exe；设备默认全 Deny", icoWrench, colAccentBg, colAccentBorder, colAccent, 880, func() {
		a.toolModalOpen = false
		a.toolForm.Err = ""
	}, func() {
		ui.Column(c).Padding(16, 18).Gap(14).Children(func() {
			ui.Scroll(c.Key("tool-modal-scroll")).
				MaxHeight(a.modalScrollMax()).
				Gap(13).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					a.renderToolPresetPicker(c)
					a.renderToolFormFields(c)
					errorText(c, a.toolForm.Err)
				})

			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, icoShield).Size(12, 12).TextColor(colTextMuted)
				hintText(c, "添加后工具默认停用；所有候选子命令默认 Deny，不会自动授权", 10.5, colTextMuted)
				ui.Box(c).Grow(1)
				busy := a.isBusy("tool:add")
				actionBtn(c, "tool-form-cancel", nil, "取消", ghostBtnStyle(), "关闭 (Esc)", busy, false, func() {
					a.toolModalOpen = false
					a.toolForm.Err = ""
				})
				actionBtn(c, "tool-form-submit", icoPlus, "添加工具", primaryBtnStyle(), "注册工具并探测一级 help（异步执行）", busy, busy, func() {
					a.submitToolForm()
				})
			})
		})
	})
	if !open && a.toolModalOpen {
		a.toolModalOpen = false
	}
}

func (a *App) renderToolPresetPicker(c *ui.Context) {
	catalog := bridge.PresetCatalog()
	form := &a.toolForm

	ui.Column(c).Gap(8).Children(func() {
		formFieldLabel(c, "1. 预设目录或自定义 exe", "选中预设会自动继承单命令模式，但仍默认全 Deny")
		// Custom option, in the same chip language as the built-in presets.
		customActive := form.Preset == ""
		ui.Column(c).Gap(5).Children(func() {
			ui.Text(c, "自定义（无预设）").FontSize(10.5).FontWeight(700).TextColor(colTextMuted).SingleLine()
			ui.Row(c).Gap(5).Wrap().Children(func() {
				customBtn := ui.ButtonBase(c.Key("preset-custom")).
					Row().
					AlignItems(ui.Center).
					Gap(6).
					Padding(4, 9).
					Radius(6).
					Background(func() ui.Color {
						if customActive {
							return colAccentBg
						}
						return colCodeBg
					}()).
					Border(1, func() ui.Color {
						if customActive {
							return colAccent
						}
						return colBorder
					}()).
					Cursor(ui.CursorPointer).
					Label("自定义绝对路径 exe").
					Tooltip("不使用内置预设：按探测到的子命令或单命令模式治理，没有内置硬黑名单")
				if customBtn.Hovered() && !customActive {
					customBtn.Background(colSurfaceHover).BorderColor(colBorderStrong)
				}
				customBtn.Transition(hoverTransition)
				customBtn.Children(func() {
					ui.Icon(c, icoTerminal).Size(12, 12).TextColor(func() ui.Color {
						if customActive {
							return colAccent
						}
						return colTextSec
					}())
					ui.Text(c, "自定义绝对路径 exe").FontSize(11.5).Font("monospace").FontWeight(func() int {
						if customActive {
							return 700
						}
						return 500
					}()).TextColor(func() ui.Color {
						if customActive {
							return colAccent
						}
						return colTextBody
					}()).SingleLine()
				}).OnClick(func() {
					prev := form.Preset
					form.Preset = ""
					form.SingleCommand = false
					if form.ID == "" || form.ID == prev {
						form.ID = ""
					}
					form.Err = ""
				})
			})
		})

		// Group catalog by category, preserving catalog order.
		categories := []string{}
		byCat := map[string][]bridge.PresetInfo{}
		for _, p := range catalog {
			if _, ok := byCat[p.Category]; !ok {
				categories = append(categories, p.Category)
			}
			byCat[p.Category] = append(byCat[p.Category], p)
		}
		for _, cat := range categories {
			ui.Column(c).Gap(5).Children(func() {
				ui.Text(c, cat).FontSize(10.5).FontWeight(700).TextColor(colTextMuted).SingleLine()
				ui.Row(c).Gap(5).Wrap().Children(func() {
					for _, p := range byCat[cat] {
						p := p
						active := form.Preset == p.ID
						chip := ui.ButtonBase(c.Key("preset-chip-"+p.ID)).
							Padding(4, 9).
							Radius(6).
							Background(func() ui.Color {
								if active {
									return colAccentBg
								}
								return colCodeBg
							}()).
							Border(1, func() ui.Color {
								if active {
									return colAccent
								}
								return colBorder
							}()).
							Cursor(ui.CursorPointer).
							Tooltip(p.Description)
						if chip.Hovered() && !active {
							chip.Background(colSurfaceHover).BorderColor(colBorderStrong)
						}
						chip.Transition(hoverTransition)
						chip.Children(func() {
							ui.Text(c, p.ID).FontSize(11.5).Font("monospace").FontWeight(func() int {
								if active {
									return 700
								}
								return 500
							}()).TextColor(func() ui.Color {
								if active {
									return colAccent
								}
								return colTextBody
							}()).SingleLine()
							if p.SingleCommand {
								ui.Box(c).Size(4, 4).Radius(999).Background(colVioletBright)
							}
						}).OnClick(func() {
							prev := form.Preset
							form.Preset = p.ID
							form.SingleCommand = p.SingleCommand
							if form.ID == "" || form.ID == prev {
								form.ID = p.ID
							}
							form.Err = ""
						})
					}
				})
			})
		}

		// Selected preset details
		var selected *bridge.PresetInfo
		for i := range catalog {
			if catalog[i].ID == form.Preset {
				p := catalog[i]
				selected = &p
				break
			}
		}
		if selected != nil {
			ui.Column(c).Padding(10, 11).Gap(6).Radius(8).Background(colCodeBg).Border(1, colBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
					ui.Text(c, selected.ID).FontSize(12).Font("monospace").FontWeight(700).TextColor(colAccent).SingleLine()
					if selected.SingleCommand {
						tinyBadge(c, "单命令预设 · 候选即整条命令", colVioletBg, colViolet)
					} else {
						tinyBadge(c, fmt.Sprintf("%d 个默认候选（全部默认 Deny）", len(selected.DefaultCandidates)), colSurface, colTextSec)
					}
					if len(selected.HardDenyFlags) > 0 {
						tinyBadge(c, fmt.Sprintf("%d 个硬锁参数", len(selected.HardDenyFlags)), colDangerBg, colDangerText)
					}
					if len(selected.HardDenyPaths) > 0 {
						tinyBadge(c, fmt.Sprintf("%d 条硬锁路径", len(selected.HardDenyPaths)), colDangerBg, colDangerText)
					}
				})
				ui.Text(c, selected.Description).FontSize(11).TextColor(colTextSec)
				if len(selected.DefaultCandidates) > 0 {
					ui.Row(c).Gap(4).Wrap().Children(func() {
						maxShow := len(selected.DefaultCandidates)
						if maxShow > 14 {
							maxShow = 14
						}
						for i := 0; i < maxShow; i++ {
							label := cmdPathLabel(selected.DefaultCandidates[i])
							ui.Box(c).Padding(1, 6).Radius(4).Background(colSurface).Border(1, colBorder).Children(func() {
								ui.Text(c, label).FontSize(10).Font("monospace").TextColor(colTextMuted).SingleLine()
							})
						}
						if len(selected.DefaultCandidates) > maxShow {
							ui.Text(c, fmt.Sprintf("+%d 更多", len(selected.DefaultCandidates)-maxShow)).FontSize(10).TextColor(colTextMuted).SingleLine()
						}
					})
				}
				if len(selected.HardDenyFlags) > 0 {
					ui.Row(c).Gap(5).Wrap().AlignItems(ui.Center).Children(func() {
						ui.Icon(c, icoLock).Size(11, 11).TextColor(colDanger)
						ui.Text(c, "硬锁参数（含 =value 与 -- 之后变体，不可解锁）").FontSize(10).FontWeight(700).TextColor(colDangerText).SingleLine()
						for i, f := range selected.HardDenyFlags {
							ui.Box(c.Key(fmt.Sprintf("preset-hd-flag-%d", i))).Padding(1, 6).Radius(4).Background(colDangerBg).Border(1, colDangerBorder).Children(func() {
								ui.Text(c, f).FontSize(10).Font("monospace").TextColor(colDangerText).SingleLine()
							})
						}
					})
				}
			})
		} else {
			ui.Text(c, "自定义工具：不做子命令预设匹配，按单命令或探测到的子命令治理；没有内置硬黑名单，参数校验需依赖策略与工作区边界。").
				FontSize(10.5).TextColor(colTextMuted)
		}
	})
}

func (a *App) renderToolFormFields(c *ui.Context) {
	form := &a.toolForm
	ui.Column(c).Gap(9).Children(func() {
		formFieldLabel(c, "2. 工具标识与可执行文件", "ID 仅允许字母/数字/_/-，可执行文件必须是绝对路径，禁止 .cmd/.bat/.ps1")
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Gap(5).Grow(1).Children(func() {
				formFieldLabel(c, "工具 ID", "")
				idInp := ui.TextInput(c.Key("tool-form-id"), &form.ID).
					Placeholder("例如 gh / mycli").
					Font("monospace").
					FontSize(12).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Invalid(form.Err != "").
					Label("工具 ID")
				if idInp.Changed() {
					form.Err = ""
				}
			})
			ui.Column(c).Gap(5).Width(190).Children(func() {
				formFieldLabel(c, "单任务超时（秒）", "可选")
				timeoutInp := ui.TextInput(c.Key("tool-form-timeout"), &form.TimeoutSecs).
					Placeholder("0 = 全局默认").
					Font("monospace").
					FontSize(12).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Label("单任务超时")
				if timeoutInp.Changed() {
					form.Err = ""
				}
			})
		})

		ui.Column(c).Gap(5).Children(func() {
			formFieldLabel(c, "可执行文件（绝对路径）", "禁止 Shell 包装脚本 .cmd/.bat/.ps1")
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				exeInp := ui.TextInput(c.Key("tool-form-exe"), &form.Executable).
					Placeholder(`例如 C:\Program Files\Git\cmd\git.exe`).
					Font("monospace").
					FontSize(12).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Invalid(form.Err != "").
					Label("可执行文件").
					Grow(1)
				if exeInp.Changed() {
					form.Err = ""
				}
				iconActionBtn(c, "tool-form-browse", icoFolder, "浏览 exe…", ghostBtnStyle(), "选择本机可执行文件", func() {
					paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
						Parent: a.win,
						Title:  "选择可执行文件",
						Filters: []mygo.FileFilter{
							{Name: "可执行文件 (*.exe)", Extensions: []string{"exe"}},
						},
					})
					if err != nil {
						form.Err = "打开文件选择器失败：" + err.Error()
						return
					}
					if len(paths) > 0 {
						form.Executable = paths[0]
						if strings.TrimSpace(form.ID) == "" || form.ID == form.Preset {
							id := toolIDFromExe(paths[0])
							if id != "" {
								form.ID = id
							}
						}
						form.Err = ""
					}
				})
			})
		})

		if form.Preset == "" {
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				single := form.SingleCommand
				sw := ui.Switch(c.Key("tool-form-single"), &single)
				if sw.Changed() {
					form.SingleCommand = single
					form.Err = ""
				}
				ui.Column(c).Gap(1).Children(func() {
					ui.Text(c, "单命令工具（不解析子命令）").FontSize(11.5).FontWeight(600).TextColor(colTextBody).SingleLine()
					ui.Text(c, "整条命令共用一条 Allow/Review/Deny 策略，适合 rg/fd/curl 之类单命令工具").FontSize(10).TextColor(colTextMuted).SingleLine()
				})
			})
		} else {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Icon(c, icoInfo).Size(12, 12).TextColor(colTextMuted)
				if form.SingleCommand {
					ui.Text(c, "该预设为单命令预设：整条命令共用一条策略，AddTool 会自动继承 SingleCommand。").FontSize(10.5).TextColor(colTextSec)
				} else {
					ui.Text(c, "该预设为多命令预设：添加后会探测一级 --help，分组可懒加载展开二级并按叶子命令逐项授权。").FontSize(10.5).TextColor(colTextSec)
				}
			})
		}
	})
}

func toolIDFromExe(exe string) string {
	base := filepath.Base(exe)
	ext := filepath.Ext(base)
	if ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	base = strings.ToLower(base)
	var b strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func (a *App) submitToolForm() {
	form := a.toolForm
	id := strings.TrimSpace(form.ID)
	exe := strings.TrimSpace(form.Executable)
	if id == "" {
		form.Err = "请输入工具 ID"
		a.toolForm = form
		return
	}
	if exe == "" {
		form.Err = "请输入可执行文件的绝对路径"
		a.toolForm = form
		return
	}
	timeout := 0
	if raw := strings.TrimSpace(form.TimeoutSecs); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > 86400 {
			form.Err = "单任务超时需为 0–86400 之间的整数（秒），留空表示使用全局默认"
			a.toolForm = form
			return
		}
		timeout = v
	}
	single := form.SingleCommand
	preset := form.Preset
	for _, p := range bridge.PresetCatalog() {
		if p.ID == preset {
			single = p.SingleCommand
			break
		}
	}
	form.Err = ""
	a.toolForm = form
	req := bridge.ToolAddRequest{
		ID:            id,
		Executable:    exe,
		Preset:        preset,
		SingleCommand: single,
		TimeoutSecs:   timeout,
	}
	a.runAsync("tool:add", func() error {
		if a.svc == nil {
			return fmt.Errorf("service unavailable")
		}
		_, err := a.svc.AddTool(req)
		return err
	}, func(err error) {
		if err != nil {
			a.toolForm.Err = err.Error()
			return
		}
		a.toolModalOpen = false
		a.toolForm = defaultToolForm()
		a.selectedToolID = id
		a.page = pageTools
		a.pushToast("已添加工具 " + id + "（默认停用、所有子命令 Deny，请扫描并逐项授权）")
	})
}

// ── Manual command modal ────────────────────────────────────────────────

func (a *App) renderManualCommandModal(c *ui.Context) {
	if !a.manualModalOpen {
		return
	}
	open := a.manualModalOpen
	modalShell(c, "manual-cmd-modal", &open, "手动补填子命令", "help 探测不到时手动补充叶子命令路径（不能覆盖硬黑名单）", icoPlus, colAccentBg, colAccentBorder, colAccent, 580, func() {
		a.manualModalOpen = false
		a.manualErr = ""
	}, func() {
		ui.Column(c).Padding(16, 18).Gap(12).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "工具").FontSize(11).FontWeight(600).TextColor(colTextMuted).SingleLine()
				ui.Text(c, a.manualToolID).FontSize(12).Font("monospace").TextColor(colTextPrimary).SingleLine()
			})
			formFieldLabel(c, "叶子子命令路径", "以空格分隔，例如 mod tidy")
			inp := ui.TextInput(c.Key("manual-path-input"), &a.manualPath).
				Placeholder("例如 mod tidy").
				Font("monospace").
				FontSize(12.5).
				Padding(8, 11).
				Radius(8).
				Background(colCodeBg).
				Border(1, colBorderStrong).
				TextColor(colTextPrimary).
				Invalid(a.manualErr != "").
				Label("叶子子命令路径").
				AutoFocus()
			if inp.Changed() {
				a.manualErr = ""
			}
			if inp.Submitted() {
				a.submitManualCommand()
			}
			ui.Text(c, "路径最多 8 段，每段不能以 - 开头或包含空格/斜杠/冒号/引号；补填后默认生成 Deny 规则，再按需授权。").
				FontSize(10.5).TextColor(colTextMuted)
			errorText(c, a.manualErr)
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Grow(1)
				iconActionBtn(c, "manual-cancel", nil, "取消", ghostBtnStyle(), "关闭 (Esc)", func() {
					a.manualModalOpen = false
					a.manualErr = ""
				})
				iconActionBtn(c, "manual-submit", icoPlus, "补填子命令", primaryBtnStyle(), "添加为叶子命令（默认 Deny）(Enter)", func() {
					a.submitManualCommand()
				})
			})
		})
	})
	if !open && a.manualModalOpen {
		a.manualModalOpen = false
	}
}

// ── MCP add modal ───────────────────────────────────────────────────────

func (a *App) renderMCPAddModal(c *ui.Context) {
	if !a.mcpModalOpen {
		return
	}
	open := a.mcpModalOpen
	modalShell(c, "mcp-add-modal", &open, "添加 MCP 服务", "支持 stdio 与 Streamable HTTP；敏感 env/headers 经 DPAPI 秘密存储，不回显明文", icoPlug, colVioletBg, colVioletBorder, colVioletBright, 840, func() {
		a.mcpModalOpen = false
		a.mcpForm = defaultMCPForm()
	}, func() {
		ui.Column(c).Padding(16, 18).Gap(12).Children(func() {
			ui.Scroll(c.Key("mcp-modal-scroll")).
				MaxHeight(a.modalScrollMax()).
				Gap(12).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					a.renderMCPFormFields(c)
					errorText(c, a.mcpForm.Err)
				})
			ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Icon(c, icoLock).Size(12, 12).TextColor(colTextMuted)
				hintText(c, "添加后服务默认停用；启用时连接并发现工具，新工具默认 Deny", 10.5, colTextMuted)
				ui.Box(c).Grow(1)
				busy := a.isBusy("mcp:add")
				actionBtn(c, "mcp-form-cancel", nil, "取消", ghostBtnStyle(), "关闭 (Esc)", busy, false, func() {
					a.mcpModalOpen = false
					a.mcpForm = defaultMCPForm()
				})
				actionBtn(c, "mcp-form-submit", icoPlus, "添加 MCP 服务", primaryBtnStyle(), "先写入秘密再注册服务（异步执行）", busy, busy, func() {
					a.submitMCPForm()
				})
			})
		})
	})
	if !open && a.mcpModalOpen {
		a.mcpModalOpen = false
		a.mcpForm = defaultMCPForm()
	}
}

func (a *App) renderMCPFormFields(c *ui.Context) {
	form := &a.mcpForm
	ui.Column(c).Gap(10).Children(func() {
		ui.Row(c).Gap(10).Children(func() {
			ui.Column(c).Gap(5).Grow(1).Children(func() {
				formFieldLabel(c, "服务 ID", "仅允许字母/数字/_/-")
				inp := ui.TextInput(c.Key("mcp-form-id"), &form.ID).
					Placeholder("例如 github / filesystem").
					Font("monospace").
					FontSize(12).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Invalid(form.Err != "").
					Label("MCP 服务 ID")
				if inp.Changed() {
					form.Err = ""
				}
			})
			ui.Column(c).Gap(5).Width(280).Children(func() {
				formFieldLabel(c, "传输方式", "")
				ui.Row(c).Gap(6).Children(func() {
					for _, tr := range []struct{ id, label string }{{"stdio", "stdio"}, {"http", "Streamable HTTP"}} {
						tr := tr
						active := form.Transport == tr.id
						btn := ui.ButtonBase(c.Key("mcp-transport-"+tr.id)).
							Padding(6, 12).
							Radius(7).
							Background(func() ui.Color {
								if active {
									return colVioletBg
								}
								return colCodeBg
							}()).
							Border(1, func() ui.Color {
								if active {
									return colVioletBorder
								}
								return colBorder
							}()).
							Cursor(ui.CursorPointer)
						if btn.Hovered() && !active {
							btn.Background(colSurfaceHover)
						}
						btn.Transition(hoverTransition)
						btn.Children(func() {
							ui.Text(c, tr.label).FontSize(11.5).FontWeight(600).TextColor(func() ui.Color {
								if active {
									return colViolet
								}
								return colTextSec
							}()).SingleLine()
						}).OnClick(func() {
							form.Transport = tr.id
							form.Err = ""
						})
					}
				})
			})
		})

		if form.Transport == "http" {
			ui.Column(c).Gap(5).Children(func() {
				formFieldLabel(c, "MCP 端点 URL", "仅允许 HTTPS；本机回环地址允许 http://127.0.0.1 / localhost")
				inp := ui.TextInput(c.Key("mcp-form-url"), &form.URL).
					Placeholder("https://example.com/mcp").
					Font("monospace").
					FontSize(12).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Invalid(form.Err != "").
					Label("MCP URL")
				if inp.Changed() {
					form.Err = ""
				}
			})
		} else {
			ui.Column(c).Gap(5).Children(func() {
				formFieldLabel(c, "stdio 可执行文件（绝对路径）", "禁止 .cmd/.bat/.ps1 包装脚本")
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					inp := ui.TextInput(c.Key("mcp-form-exe"), &form.Executable).
						Placeholder(`例如 C:\Program Files\nodejs\node.exe`).
						Font("monospace").
						FontSize(12).
						Padding(8, 10).
						Radius(8).
						Background(colCodeBg).
						Border(1, colBorderStrong).
						TextColor(colTextPrimary).
						Invalid(form.Err != "").
						Label("MCP 可执行文件").
						Grow(1)
					if inp.Changed() {
						form.Err = ""
					}
					iconActionBtn(c, "mcp-form-browse", icoFolder, "浏览", ghostBtnStyle(), "选择本机可执行文件", func() {
						paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
							Parent: a.win,
							Title:  "选择 MCP stdio 可执行文件",
							Filters: []mygo.FileFilter{
								{Name: "可执行文件 (*.exe)", Extensions: []string{"exe"}},
							},
						})
						if err != nil {
							form.Err = "打开文件选择器失败：" + err.Error()
							return
						}
						if len(paths) > 0 {
							form.Executable = paths[0]
							form.Err = ""
						}
					})
				})
			})
			ui.Column(c).Gap(5).Children(func() {
				formFieldLabel(c, "启动参数（每行一个，原样传递）", "不建议写入凭证明文，请用下方秘密引用注入")
				argsInp := ui.TextArea(c.Key("mcp-form-args"), &form.ArgsText).
					Placeholder("例如：\nC:\\tools\\mcp-server.js\n--stdio").
					Font("monospace").
					FontSize(11.5).
					Padding(8, 10).
					Radius(8).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Label("启动参数").
					Lines(3, 6)
				if argsInp.Changed() {
					form.Err = ""
				}
			})
		}

		a.renderMCPSecretRows(c, "环境变量 → 秘密引用", "env", &form.EnvRows)
		a.renderMCPSecretRows(c, "请求头 → 秘密引用", "header", &form.HeaderRows)

		ui.Row(c).AlignItems(ui.Start).Gap(7).Children(func() {
			ui.Icon(c, icoLock).Size(12, 12).TextColor(colVioletBright)
			ui.Text(c, "秘密值经 SetSecret 写入 DPAPI 秘密存储，提交后立即从表单与内存清除，绝不出现在快照、日志或界面回显中；引用名留空或值留空时按「已存在秘密引用」处理。").
				FontSize(10.5).LineHeight(1.4).TextColor(colTextMuted).Grow(1)
		})
	})
}

func (a *App) renderMCPSecretRows(c *ui.Context, title, kind string, rows *[]mcpSecretRow) {
	ui.Column(c).Gap(6).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, title).FontSize(11).FontWeight(600).TextColor(colTextSec).SingleLine()
			ui.Text(c, fmt.Sprintf("%d 项", len(*rows))).FontSize(10).Font("monospace").TextColor(colTextMuted).SingleLine()
			ui.Box(c).Grow(1)
			miniIconBtn(c, "mcp-add-"+kind, icoPlus, "添加一行", colAccent, "添加一条 "+title, func() {
				*rows = append(*rows, mcpSecretRow{})
			})
		})
		if len(*rows) == 0 {
			ui.Text(c, "（可选）未配置任何 "+title+"。").FontSize(10.5).TextColor(colTextMuted)
			return
		}
		for i := range *rows {
			i := i
			row := &(*rows)[i]
			ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
				if kind == "env" {
					nameInp := ui.TextInput(c.Key(fmt.Sprintf("mcp-%s-name-%d", kind, i)), &row.Name).
						Placeholder("名称，如 GITHUB_TOKEN").
						Font("monospace").
						FontSize(11).
						Padding(6, 8).
						Radius(7).
						Background(colCodeBg).
						Border(1, colBorderStrong).
						TextColor(colTextPrimary).
						Label(title + " 名称").
						Grow(1)
					if nameInp.Changed() {
						a.mcpForm.Err = ""
					}
				} else {
					nameInp := ui.TextInput(c.Key(fmt.Sprintf("mcp-%s-name-%d", kind, i)), &row.Name).
						Placeholder("请求头名，如 Authorization").
						Font("monospace").
						FontSize(11).
						Padding(6, 8).
						Radius(7).
						Background(colCodeBg).
						Border(1, colBorderStrong).
						TextColor(colTextPrimary).
						Label(title + " 名称").
						Grow(1)
					if nameInp.Changed() {
						a.mcpForm.Err = ""
					}
				}
				refInp := ui.TextInput(c.Key(fmt.Sprintf("mcp-%s-ref-%d", kind, i)), &row.Ref).
					Placeholder("secret ref").
					Font("monospace").
					FontSize(11).
					Padding(6, 8).
					Radius(7).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Label(title + " 秘密引用").
					Grow(1)
				if refInp.Changed() {
					a.mcpForm.Err = ""
				}
				valInp := ui.TextInput(c.Key(fmt.Sprintf("mcp-%s-val-%d", kind, i)), &row.Value).
					Placeholder("值（写入后清空）").
					Font("monospace").
					FontSize(11).
					Padding(6, 8).
					Radius(7).
					Background(colCodeBg).
					Border(1, colBorderStrong).
					TextColor(colTextPrimary).
					Label(title + " 秘密值（只写）").
					Grow(1)
				valInp.Password()
				if valInp.Changed() {
					a.mcpForm.Err = ""
				}
				miniIconBtn(c, fmt.Sprintf("mcp-%s-remove-%d", kind, i), icoX, "", colTextSec, "删除该行", func() {
					*rows = append((*rows)[:i], (*rows)[i+1:]...)
				})
			})
		}
	})
}

func (a *App) submitMCPForm() {
	form := a.mcpForm
	id := strings.TrimSpace(form.ID)
	if id == "" {
		form.Err = "请输入 MCP 服务 ID"
		a.mcpForm = form
		return
	}
	transport := form.Transport
	if transport == "" {
		transport = "stdio"
	}
	req := bridge.MCPAddRequest{
		ID:          id,
		Transport:   transport,
		EnvRefs:     map[string]string{},
		HeadersRefs: map[string]string{},
	}
	switch transport {
	case "stdio":
		exe := strings.TrimSpace(form.Executable)
		if exe == "" {
			form.Err = "stdio 服务需要绝对路径的可执行文件"
			a.mcpForm = form
			return
		}
		req.Executable = exe
		args := []string{}
		for _, line := range strings.Split(strings.ReplaceAll(form.ArgsText, "\r\n", "\n"), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			args = append(args, line)
		}
		req.Args = args
	case "http":
		urlStr := strings.TrimSpace(form.URL)
		if urlStr == "" {
			form.Err = "http 服务需要填写 MCP 端点 URL"
			a.mcpForm = form
			return
		}
		req.URL = urlStr
	default:
		form.Err = "不支持的传输方式：" + transport
		a.mcpForm = form
		return
	}

	type secretPair struct{ ref, value string }
	secrets := make([]secretPair, 0, len(form.EnvRows)+len(form.HeaderRows))
	collect := func(rows []mcpSecretRow, target map[string]string, kind string) string {
		for _, r := range rows {
			name := strings.TrimSpace(r.Name)
			ref := strings.TrimSpace(r.Ref)
			val := r.Value // keep exact value (may contain significant spaces)
			if name == "" && ref == "" && val == "" {
				continue
			}
			if name == "" {
				return kind + "：存在缺少名称的行"
			}
			if ref == "" {
				return kind + "：" + name + " 缺少 secret ref"
			}
			if val != "" {
				secrets = append(secrets, secretPair{ref: ref, value: val})
			}
			target[name] = ref
		}
		return ""
	}
	if msg := collect(form.EnvRows, req.EnvRefs, "环境变量"); msg != "" {
		form.Err = msg
		a.mcpForm = form
		return
	}
	if msg := collect(form.HeaderRows, req.HeadersRefs, "请求头"); msg != "" {
		form.Err = msg
		a.mcpForm = form
		return
	}

	// Scrub secret values from the live form immediately; only the local
	// copy is handed to the background submission.
	form.Err = ""
	for i := range form.EnvRows {
		form.EnvRows[i].Value = ""
	}
	for i := range form.HeaderRows {
		form.HeaderRows[i].Value = ""
	}
	a.mcpForm = form

	a.runAsync("mcp:add", func() error {
		if a.svc == nil {
			return fmt.Errorf("service unavailable")
		}
		for _, s := range secrets {
			if err := a.svc.SetSecret(s.ref, s.value); err != nil {
				return fmt.Errorf("保存秘密引用 %s 失败: %w", s.ref, err)
			}
		}
		_, err := a.svc.AddMCPServer(req)
		return err
	}, func(err error) {
		if err != nil {
			a.mcpForm.Err = err.Error()
			return
		}
		a.mcpModalOpen = false
		a.mcpForm = defaultMCPForm()
		a.selectedMCPID = id
		a.schemaPreview = ""
		a.page = pageMCP
		a.pushToast("已添加 MCP 服务 " + id + "（默认停用；启用并刷新后新工具默认 Deny）")
	})
}

// ── One-time token modal ────────────────────────────────────────────────

func (a *App) renderTokenModal(c *ui.Context) {
	if !a.tokenModalOpen && a.oneTimeToken == "" {
		return
	}
	open := a.tokenModalOpen
	modalShell(c, "token-modal", &open, defaultStr(a.tokenModalTitle, "新凭证（仅显示一次）"), "一次性展示 · 关闭后立即从内存清除", icoKey, colVioletBg, colVioletBorder, colVioletBright, 620, a.closeTokenModal, func() {
		ui.Column(c).Padding(16, 18).Gap(12).Children(func() {
			if a.tokenModalNote != "" {
				infoBanner(c, colAmberBg, colAmberBorder, colAmberText, icoAlert, a.tokenModalNote)
			}
			ui.Column(c).Padding(11, 12).Gap(8).Radius(9).Background(colCodeBg).Border(1, colVioletBorder).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					ui.Icon(c, icoLock).Size(13, 13).TextColor(colVioletBright)
					ui.Text(c, "完整凭证（仅本次显示）").FontSize(10.5).FontWeight(600).TextColor(colViolet).SingleLine()
					ui.Box(c).Grow(1)
					miniIconBtn(c, "token-modal-copy", icoCopy, "复制凭证", colViolet, "复制完整凭证到剪贴板", func() {
						c.WriteClipboard(a.oneTimeToken)
						c.Toast("已复制新凭证，请立即妥善保存")
					})
				})
				ui.Box(c).Padding(8, 9).Radius(7).Background(colSurface).Border(1, colBorderStrong).Children(func() {
					ui.Text(c, a.oneTimeToken).FontSize(11.5).LineHeight(1.45).Font("monospace").FontWeight(600).TextColor(colViolet).Selectable()
				})
			})
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "常规视图只展示掩码 TokenMasked，此完整凭证不会写入快照、日志或配置文件明文。").FontSize(10.5).TextColor(colTextMuted).Grow(1)
				iconActionBtn(c, "token-modal-close-btn", icoCheck, "我已保存，关闭", primaryBtnStyle(), "关闭并清除内存中的完整凭证", func() {
					a.closeTokenModal()
				})
			})
		})
	})
	// Handle backdrop / Esc dismissal: DialogBase clears open; make sure the
	// plaintext token is discarded as well.
	if !open && a.tokenModalOpen {
		a.closeTokenModal()
	}
}
