package desktop

import (
	"fmt"
	"path/filepath"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func (a *App) renderSecurityPage(c *ui.Context, snap bridge.Snapshot) {
	auth := snap.Auth
	installBusy := a.isBusy("auth:install")
	installDir := ""
	installExe := ""
	configPath := ""
	if a.svc != nil {
		installDir = a.svc.InstallDir()
		installExe = filepath.Join(installDir, "gb.exe")
		configPath = a.svc.ConfigPath()
	}
	clientPath := auth.ClientPath
	if clientPath == "" {
		clientPath = installExe
	}

	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "安全设置", "客户端安装、严格模式与凭证轮换；凭证明文仅在轮换/启用严格模式时一次性展示，常规视图只显示掩码", nil)
		ui.Scroll(c.Key("security-scroll")).
			Grow(1).
			Padding(0, 0, 10, 0).
			Gap(12).
			ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
			Children(func() {
				// ── Client install ─────────────────────────────────────
				ui.Column(c).Padding(14, 15).Gap(10).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Wrap().Children(func() {
						ui.Icon(c, icoDownload).Size(15, 15).TextColor(colAccent)
						ui.Text(c, "客户端安装（gb.exe）").FontSize(12.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						if auth.ClientInstalled {
							statusPillIcon(c, icoCheck, "已安装", colEmeraldBg, colEmeraldText, colEmerald)
						} else {
							statusPillIcon(c, icoAlert, "未安装", colAmberBg, colAmberText, colAmber)
						}
						identLabel, identBg, identFg := clientIdentityBadge(auth.ClientIdentityState)
						tinyBadge(c, identLabel, identBg, identFg)
						ui.Box(c).Grow(1)
						actionBtn(c, "sec-install-btn", icoDownload, "安装客户端", primaryBtnStyle(), "将 gb.exe 安装到安装目录并记录程序身份（耗时操作，异步执行）", installBusy, installBusy, func() {
							a.installClient()
						})
					})
					ui.Text(c, "安装器会把 gb.exe 复制到受控目录并记录程序身份（sha256），用于数据管道校验调用方进程路径与程序身份；无感模式同时写入 gb.token 供 gb.exe 自动读取。").
						FontSize(11).LineHeight(1.4).TextColor(colTextSec)
					ui.Row(c).Gap(7).Wrap().Children(func() {
						a.secInfoChip(c, "sec-install-dir", "安装目录", installDir, colTextBody, false)
						a.secInfoChip(c, "sec-client-path", "客户端路径", clientPath, colTextBody, true)
						a.secInfoChip(c, "sec-config-path", "配置路径", configPath, colTextSec, true)
						if auth.ClientIdentity != "" {
							short := auth.ClientIdentity
							if len(short) > 16 {
								short = short[:16] + "…"
							}
							a.secInfoChip(c, "sec-identity", "程序身份", short, colViolet, false)
						}
					})
					if len(auth.Clients) > 0 {
						ui.Text(c, fmt.Sprintf("已登记客户端槽位（%d）：每个槽位独立校验精确路径、宿主用户与实时程序身份；同一宿主账号下的槽位共享数据凭证与任务可见范围。", len(auth.Clients))).
							FontSize(10.5).LineHeight(1.35).TextColor(colTextMuted)
						ui.Column(c).Gap(4).Children(func() {
							for i, cl := range auth.Clients {
								slot := cl
								label, bg, fg := clientIdentityBadge(slot.IdentityState)
								tokLabel := "gb.token 未部署"
								tokBg, tokFg := colSurface, colTextSec
								if slot.TokenDeployed {
									tokLabel = "gb.token 已部署"
									tokBg, tokFg = colEmeraldBg, colEmeraldText
								}
								ui.Row(c.Key(fmt.Sprintf("sec-slot-%d", i))).
									AlignItems(ui.Center).Gap(7).Padding(5, 8).Radius(6).
									Background(colCodeBg).Border(1, colBorder).Children(func() {
									ui.Text(c, slot.Path).FontSize(10.5).Font("monospace").TextColor(colTextBody).Selectable().Grow(1)
									tinyBadge(c, label, bg, fg)
									tinyBadge(c, tokLabel, tokBg, tokFg)
								})
							}
						})
					}
					if auth.ClientIdentityState == "changed" || auth.ClientIdentityState == "missing" || auth.ClientIdentityState == "unrecorded" {
						infoBanner(c, colAmberBg, colAmberBorder, colAmberText, icoAlert, "已记录的 gb.exe 程序身份与磁盘文件不一致或文件缺失：请重新扫描/安装客户端，否则数据管道会拒绝调用方。")
					}
					if installBusy {
						ui.Row(c).AlignItems(ui.Center).Gap(7).Children(func() {
							ui.Spinner(c).Size(12, 12).TextColor(colAccent)
							ui.Text(c, "正在安装客户端并校验程序身份…").FontSize(11).TextColor(colAccent)
						})
					}
				})

				// ── Credentials ────────────────────────────────────────
				ui.Column(c).Padding(14, 15).Gap(10).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, icoKey).Size(15, 15).TextColor(colVioletBright)
						ui.Text(c, "数据面凭证").FontSize(12.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						if auth.TokenDeployed {
							statusPillIcon(c, icoCheck, "已部署 gb.token", colEmeraldBg, colEmeraldText, colEmerald)
						} else if auth.Strict {
							statusPillIcon(c, icoLock, "严格模式 · 不落盘", colVioletBg, colViolet, colVioletBright)
						} else {
							statusPillIcon(c, icoAlert, "未部署", colAmberBg, colAmberText, colAmber)
						}
						ui.Box(c).Grow(1)
						if a.confirmKey == "rotate-token" {
							iconActionBtn(c, "sec-rotate-confirm", icoCheck, "确认轮换", dangerBtnStyle(), "确认立即轮换凭证，旧凭证立即失效", func() {
								a.confirmKey = ""
								a.rotateToken()
							})
							miniIconBtn(c, "sec-rotate-cancel", icoX, "取消", colTextSec, "", func() {
								a.confirmKey = ""
							})
						} else {
							iconActionBtn(c, "sec-rotate-btn", icoRefresh, "轮换凭证", dangerBtnStyle(), "生成新的数据面凭证，旧凭证立即失效；新凭证仅展示一次", func() {
								a.confirmKey = "rotate-token"
							})
						}
					})
					ui.Row(c).Padding(10, 12).Gap(8).AlignItems(ui.Center).Radius(8).Background(colCodeBg).Border(1, colBorderStrong).Children(func() {
						ui.Icon(c, icoLock).Size(13, 13).TextColor(colVioletBright)
						masked := auth.TokenMasked
						if masked == "" {
							masked = "(未生成)"
						}
						ui.Text(c, masked).FontSize(13).Font("monospace").TextColor(colViolet).Selectable().Grow(1)
						ui.Text(c, "仅展示掩码").FontSize(10).TextColor(colTextMuted).SingleLine()
					})
					ui.Text(c, "安全约定：常规界面、快照与日志只保留掩码；完整凭证仅在轮换或启用严格模式时于一次性弹窗中显示，关闭后立即从内存清除。").
						FontSize(11).TextColor(colTextSec)
					ui.Row(c).Gap(7).Wrap().Children(func() {
						a.secInfoChip(c, "sec-token-ref", "凭证引用", auth.TokenRef, colTextBody, false)
						if auth.TokenPath != "" {
							a.secInfoChip(c, "sec-token-path", "gb.token 路径", auth.TokenPath, colTextBody, true)
						}
					})
					stats := auth.Stats
					ui.Row(c).Padding(9, 11).Gap(8).AlignItems(ui.Center).Radius(8).Background(func() ui.Color {
						if stats.BlockedCount > 0 {
							return colDangerBg
						}
						return colCodeBg
					}()).Border(1, colBorder).Children(func() {
						ui.Icon(c, icoShield).Size(13, 13).TextColor(func() ui.Color {
							if stats.BlockedCount > 0 {
								return colDanger
							}
							return colTextMuted
						}())
						ui.Text(c, fmt.Sprintf("已拦截未授权请求：%d 次", stats.BlockedCount)).FontSize(11.5).FontWeight(600).TextColor(colTextPrimary).SingleLine()
						if stats.BlockedCount > 0 {
							detail := ""
							if stats.LastBlockedAt != "" {
								detail += "最近 " + stats.LastBlockedAt
							}
							if stats.LastBlockedPath != "" {
								detail += " · " + stats.LastBlockedPath
							}
							if stats.LastBlockedPeer != "" {
								detail += " · " + stats.LastBlockedPeer
							}
							ui.Text(c, strings.TrimLeft(detail, " ·")).FontSize(10.5).Font("monospace").TextColor(colDangerText).SingleLine().Grow(1)
						} else {
							ui.Box(c).Grow(1)
						}
					})
				})

				// ── Strict mode ────────────────────────────────────────
				ui.Column(c).Padding(14, 15).Gap(10).Radius(10).Background(colSurface).Border(1, colBorder).Children(func() {
					ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
						ui.Icon(c, icoShield).Size(15, 15).TextColor(colVioletBright)
						ui.Text(c, "严格模式").FontSize(12.5).FontWeight(700).TextColor(colTextPrimary).SingleLine()
						if auth.Strict {
							tinyBadge(c, "已启用", colVioletBg, colViolet)
						} else {
							tinyBadge(c, "无感模式", colSurface, colTextSec)
						}
						ui.Box(c).Grow(1)
						strict := auth.Strict
						sw := ui.Switch(c.Key("sec-strict-switch"), &strict)
						if sw.Changed() {
							a.setStrict(strict)
						}
					})
					ui.Text(c, "开启严格模式时：轮换数据面凭证、移除 gb.token、要求调用方每次显式携带 -key 或设置 GEMINI_BRIDGE_TOKEN，并使每次连接都校验调用方 gb.exe 的程序身份；关闭后重新部署 gb.token 恢复无感模式。开启严格模式产生的新凭证会以一次性弹窗展示。").
						FontSize(11).LineHeight(1.45).TextColor(colTextSec)
					for _, line := range []string{
						"无感模式：安装器把凭证写入 ~/.gemini/users/user1/gb.token，gb.exe 自动读取，不向 Agent 暴露密钥。",
						"严格模式：不落盘 gb.token，调用方必须显式提供凭证；同时校验 gb.exe 程序身份（sha256）与调用方进程路径。",
					} {
						ui.Row(c).AlignItems(ui.Start).Gap(7).Children(func() {
							ui.Box(c).Size(5, 5).Radius(999).Background(colTextMuted).MarginTop(6)
							ui.Text(c, line).FontSize(11).LineHeight(1.4).TextColor(colTextMuted).Grow(1)
						})
					}
				})
			})
	})
}

func clientIdentityBadge(state string) (label string, bg, fg ui.Color) {
	switch state {
	case "ok":
		return "身份一致", colEmeraldBg, colEmeraldText
	case "changed":
		return "身份已变更", colAmberBg, colAmberText
	case "missing":
		return "客户端缺失", colDangerBg, colDangerText
	case "unrecorded":
		return "身份未记录", colAmberBg, colAmberText
	case "unconfigured":
		return "未配置", colSurface, colTextSec
	default:
		return state, colSurface, colTextSec
	}
}

func (a *App) secInfoChip(c *ui.Context, key, label, val string, fg ui.Color, copyable bool) {
	if strings.TrimSpace(val) == "" {
		return
	}
	if copyable {
		metaChip(c, key, label, val, fg, func() {
			c.WriteClipboard(val)
			c.Toast("已复制 " + label)
		})
		return
	}
	metaChip(c, key, label, val, fg, nil)
}

func (a *App) installClient() {
	key := "auth:install"
	if a.isBusy(key) {
		return
	}
	a.runAsync(key, func() error {
		_, err := a.svc.InstallClient(false)
		return err
	}, func(err error) {
		if err != nil {
			a.pushToast("安装客户端失败：" + err.Error())
			return
		}
		snap := a.svc.Snapshot()
		if snap.Auth.Strict {
			a.pushToast("客户端已安装（严格模式：不写入 gb.token；如需新凭证请使用『轮换凭证』）")
		} else {
			a.pushToast("客户端已安装：gb.exe 与 gb.token 已部署到 " + a.svc.InstallDir())
		}
	})
}
