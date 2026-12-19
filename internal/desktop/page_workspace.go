package desktop

import (
	"fmt"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func (a *App) renderWorkspacePage(c *ui.Context, snap bridge.Snapshot) {
	ws := snap.Workspace
	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "工作区", "管理允许访问的根目录与默认工作目录；空白配置默认拒绝一切请求（Fail-Closed）", nil)
		ui.Scroll(c.Key("workspace-scroll")).
			Grow(1).
			Padding(0, 0, 10, 0).
			Gap(12).
			ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
			Children(func() {
				// Boundary explanation
				ui.Column(c).Padding(13, 14).Gap(8).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
						ui.Icon(c, icoShield).Size(14, 14).TextColor(colVioletBright)
						ui.Text(c, "真实路径校验边界").FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
					})
					for _, line := range []string{
						"默认拒绝：未设置默认工作区时，所有请求都会被拒绝，直到显式添加允许根目录并指定默认目录。",
						"真实路径解析：根目录与请求 cwd 会解析为真实路径（Windows GetFinalPathNameByHandle），并通过 Junction/Symlink 校验，越界立即 rejected。",
						"路径语言：仅支持绝对路径；可输入 ~ 开头展开为当前用户主目录；不支持相对路径或通配符。",
						"子路径继承：请求 cwd 必须位于某个允许根目录之内（或等于根目录），工作区映射与参数校验也按该边界执行。",
					} {
						ui.Row(c).AlignItems(ui.Start).Gap(7).Children(func() {
							ui.Box(c).Size(5, 5).Radius(999).Background(colTextMuted).MarginTop(6)
							ui.Text(c, line).FontSize(11.5).LineHeight(1.45).TextColor(colTextSec).Grow(1)
						})
					}
				})

				// Default workspace
				ui.Column(c).Padding(13, 14).Gap(9).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, icoFolder).Size(14, 14).TextColor(colEmerald)
						ui.Text(c, "默认工作目录").FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						ui.Box(c).Grow(1)
						if ws.Default != "" {
							statusPillIcon(c, icoCheck, "已设置", colEmeraldBg, colEmeraldText, colEmerald)
						} else {
							statusPillIcon(c, icoAlert, "未设置 · 默认拒绝", colAmberBg, colAmberText, colAmber)
						}
					})
					if ws.Default != "" {
						ui.Row(c).Padding(8, 10).Radius(8).Background(colCodeBg).Border(1, colBorder).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Text(c, ws.Default).FontSize(12).Font("monospace").TextColor(colTextPrimary).Selectable().Grow(1)
							miniIconBtn(c, "ws-copy-default", icoCopy, "复制", colTextSec, "复制默认目录", func() {
								c.WriteClipboard(ws.Default)
								c.Toast("已复制默认工作目录")
							})
						})
					} else {
						ui.Text(c, "当前没有默认工作区：所有 CLI/MCP 请求都会因工作区未配置而被拒绝。请添加至少一个根目录并设为默认。").
							FontSize(11.5).TextColor(colAmberText)
					}
				})

				// Allowed roots
				ui.Column(c).Padding(13, 14).Gap(9).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Text(c, fmt.Sprintf("允许的根目录 · %d", len(ws.Roots))).FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						ui.Box(c).Grow(1)
						hintText(c, "增/删根目录与默认目录均写入配置并立即生效", 10.5, colTextMuted)
					})
					if len(ws.Roots) == 0 {
						ui.Row(c).Padding(14, 10).Radius(8).Background(colCodeBg).Border(1, colBorder).AlignItems(ui.Center).Gap(8).Children(func() {
							ui.Icon(c, icoInfo).Size(13, 13).TextColor(colTextMuted)
							ui.Text(c, "尚未添加任何允许根目录。").FontSize(11.5).TextColor(colTextMuted)
						})
					}
					for _, root := range ws.Roots {
						root := root
						isDefault := root == ws.Default
						ui.Row(c.Key("ws-root-"+root)).
							Padding(8, 10).
							Radius(8).
							Background(colCodeBg).
							Border(1, colBorder).
							AlignItems(ui.Center).
							Gap(8).
							Children(func() {
								ui.Icon(c, icoFolder).Size(13, 13).TextColor(func() ui.Color {
									if isDefault {
										return colEmerald
									}
									return colTextSec
								}())
								ui.Text(c, root).FontSize(11.5).Font("monospace").TextColor(colTextBody).Selectable().Grow(1)
								if isDefault {
									tinyBadge(c, "默认", colEmeraldBg, colEmeraldText)
								} else {
									miniIconBtn(c, "ws-set-default-"+root, icoCheck, "设为默认", colAccent, "设为默认工作目录", func() {
										a.setDefaultWorkspace(root)
									})
								}
								if a.confirmKey == "ws-remove:"+root {
									miniIconBtn(c, "ws-remove-confirm-"+root, icoCheck, "确认移除", colDanger, "确认移除该根目录", func() {
										a.removeWorkspaceRoot(root)
									})
									miniIconBtn(c, "ws-remove-cancel-"+root, icoX, "取消", colTextSec, "", func() {
										a.confirmKey = ""
									})
								} else {
									miniIconBtn(c, "ws-remove-"+root, icoTrash, "移除", colTextSec, "移除该允许根目录", func() {
										a.confirmKey = "ws-remove:" + root
									})
								}
							})
					}
				})

				// Add root
				ui.Column(c).Padding(13, 14).Gap(8).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Text(c, "添加允许的根目录").FontSize(12).FontWeight(700).TextColor(colTextPrimary).SingleLine()
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						inp := ui.TextInput(c.Key("ws-add-input"), &a.workspaceInput).
							Placeholder(`绝对路径，例如 C:\Users\you\projects 或 ~/projects`).
							Font("monospace").
							FontSize(12).
							Padding(8, 11).
							Radius(8).
							Background(colCodeBg).
							Border(1, colBorderStrong).
							TextColor(colTextPrimary).
							Invalid(a.workspaceErr != "").
							Label("允许的根目录").
							Grow(1)
						if inp.Changed() {
							a.workspaceErr = ""
						}
						if inp.Submitted() {
							a.addWorkspaceRoot()
						}
						miniIconBtn(c, "ws-browse", icoFolder, "浏览目录…", colTextBody, "选择本机目录", func() {
							paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
								Parent:            a.win,
								Title:             "选择允许的工作区根目录",
								Directory:         true,
								CreateDirectories: true,
							})
							if err != nil {
								a.workspaceErr = "打开目录选择器失败：" + err.Error()
								return
							}
							if len(paths) > 0 {
								a.workspaceInput = paths[0]
								a.workspaceErr = ""
							}
						})
						iconActionBtn(c, "ws-add-btn", icoPlus, "添加根目录", primaryBtnStyle(), "校验真实路径并加入允许列表", func() {
							a.addWorkspaceRoot()
						})
					})
					errorText(c, a.workspaceErr)
				})
			})
	})
}

func (a *App) addWorkspaceRoot() {
	raw := strings.TrimSpace(a.workspaceInput)
	if raw == "" {
		a.workspaceErr = "请输入目录路径（绝对路径，或 ~ 开头）"
		return
	}
	if a.svc == nil {
		a.workspaceErr = "服务不可用"
		return
	}
	if err := a.svc.AddWorkspaceRoot(raw); err != nil {
		a.workspaceErr = err.Error()
		return
	}
	a.workspaceInput = ""
	a.workspaceErr = ""
	a.pushToast("已添加允许根目录：" + raw)
	a.invalidateWindow()
}

func (a *App) removeWorkspaceRoot(dir string) {
	if a.svc == nil {
		return
	}
	if err := a.svc.RemoveWorkspaceRoot(dir); err != nil {
		a.pushToast("移除根目录失败：" + err.Error())
		a.confirmKey = ""
		return
	}
	a.confirmKey = ""
	a.pushToast("已移除允许根目录：" + dir)
	a.invalidateWindow()
}

func (a *App) setDefaultWorkspace(dir string) {
	if a.svc == nil {
		return
	}
	if err := a.svc.SetDefaultWorkspace(dir); err != nil {
		a.pushToast("设置默认工作目录失败：" + err.Error())
		return
	}
	a.pushToast("默认工作目录已设为：" + dir)
	a.invalidateWindow()
}
