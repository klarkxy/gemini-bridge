package desktop

import (
	"fmt"
	"strings"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

func auditKindBadge(kind string) (label string, bg, fg ui.Color) {
	switch kind {
	case "policy":
		return "策略判定", colDangerBg, colDangerText
	case "auth":
		return "鉴权/连接", colVioletBg, colViolet
	case "tool":
		return "CLI 工具", colAccentBg, colAccent
	case "mcp":
		return "MCP", colVioletBg, colViolet
	case "job":
		return "任务", colEmeraldBg, colEmeraldText
	case "workspace":
		return "工作区", colTealBg, colTealText
	case "config":
		return "配置", colAmberBg, colAmberText
	case "install":
		return "安装", colEmeraldBg, colEmeraldText
	case "secret":
		return "秘密", colVioletBg, colViolet
	default:
		return defaultStr(kind, "其他"), colSurface, colTextSec
	}
}

func auditIsDeny(e bridge.AuditEntry) bool {
	switch e.Action {
	case "reject", "peer-rejected", "unauthorized":
		return true
	}
	return e.Kind == "policy"
}

func auditIsPolicy(e bridge.AuditEntry) bool {
	if auditIsDeny(e) {
		return false
	}
	switch e.Kind {
	case "tool", "mcp", "config", "workspace":
		return true
	}
	return false
}

func filterAudit(entries []bridge.AuditEntry, filter string) []bridge.AuditEntry {
	if filter == "" || filter == "all" {
		return entries
	}
	out := make([]bridge.AuditEntry, 0, len(entries))
	for _, e := range entries {
		keep := false
		switch filter {
		case "deny":
			keep = auditIsDeny(e)
		case "policy":
			keep = auditIsPolicy(e)
		case "job":
			keep = e.Kind == "job"
		case "auth":
			keep = e.Kind == "auth" || e.Kind == "install"
		}
		if keep {
			out = append(out, e)
		}
	}
	return out
}

func (a *App) renderAuditPage(c *ui.Context, snap bridge.Snapshot) {
	var entries []bridge.AuditEntry
	if a.svc != nil {
		entries = a.svc.ListAudit(200)
	} else {
		entries = snap.Audit
	}
	visible := filterAudit(entries, a.auditFilter)

	ui.Column(c).Fill().Padding(a.pagePadding()...).Gap(12).Children(func() {
		pageHeader(c, "审计", "拒绝记录、策略变更与 Peer 拒绝；关联 job_id 可直达任务详情；审计内容不含任何凭证明文", func() {
			miniIconBtn(c, "audit-refresh", icoRefresh, "刷新", colTextBody, "重新读取审计记录", func() {
				a.invalidateWindow()
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
			type filterDef struct {
				id, label string
			}
			defs := []filterDef{
				{"all", "全部"},
				{"deny", "拒绝 / 未授权"},
				{"policy", "策略变更"},
				{"job", "任务操作"},
				{"auth", "鉴权 / 安装"},
			}
			for _, d := range defs {
				d := d
				active := a.auditFilter == d.id || (d.id == "all" && a.auditFilter == "")
				btn := ui.ButtonBase(c.Key("audit-filter-"+d.id)).
					Padding(5, 10).
					Radius(999).
					Background(func() ui.Color {
						if active {
							return colAccentBg
						}
						return colSurface
					}()).
					Border(1, func() ui.Color {
						if active {
							return colAccent
						}
						return colBorder
					}()).
					Cursor(ui.CursorPointer)
				if btn.Hovered() && !active {
					btn.Background(colSurfaceHover)
				}
				btn.Transition(hoverTransition)
				btn.Children(func() {
					ui.Text(c, d.label).FontSize(11).FontWeight(600).TextColor(func() ui.Color {
						if active {
							return colAccent
						}
						return colTextSec
					}()).SingleLine()
				}).OnClick(func() {
					a.auditFilter = d.id
					a.invalidateWindow()
				})
			}
			ui.Box(c).Grow(1)
			ui.Text(c, fmt.Sprintf("显示 %d / %d 条", len(visible), len(entries))).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
		})

		ui.Column(c).Grow(1).FillWidth().Background(colSurface).Border(1, colBorder).Radius(10).Clip().Children(func() {
			ui.Scroll(c.Key("audit-scroll")).
				Fill().
				Padding(8).
				Gap(6).
				ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 10, ThumbWidth: 5}).
				Children(func() {
					if len(visible) == 0 {
						ui.Column(c).Padding(28, 16).Gap(7).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icoScroll).Size(22, 22).TextColor(colTextMuted)
							ui.Text(c, "暂无审计记录").FontSize(12.5).FontWeight(600).TextColor(colTextBody)
							ui.Text(c, "策略拒绝、未授权访问、Peer 拒绝与策略/凭证变更都会记录在这里").FontSize(11).TextColor(colTextMuted).TextAlign(ui.Center)
						})
						return
					}
					for i, e := range visible {
						e := e
						a.renderAuditRow(c, i, e)
					}
				})
		})
	})
}

func (a *App) renderAuditRow(c *ui.Context, idx int, e bridge.AuditEntry) {
	kindLabel, kbg, kfg := auditKindBadge(e.Kind)
	isDanger := auditIsDeny(e)
	bg := colCodeBg
	bord := colBorder
	if isDanger {
		bg = colDangerBg
		bord = colDangerBorder
	}
	ui.Column(c.Key(fmt.Sprintf("audit-row-%d-%s-%s", idx, e.Kind, e.Time))).
		Padding(8, 10).
		Gap(4).
		Radius(8).
		Background(bg).
		Border(1, bord).
		Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(7).Wrap().Children(func() {
				ui.Text(c, fmtTime(e.Time)).FontSize(10.5).Font("monospace").TextColor(colTextMuted).SingleLine()
				tinyBadge(c, kindLabel, kbg, kfg)
				ui.Text(c, e.Action).FontSize(11.5).FontWeight(700).Font("monospace").TextColor(func() ui.Color {
					if isDanger {
						return colDangerText
					}
					return colTextPrimary
				}()).SingleLine()
				if e.Tool != "" {
					tinyBadge(c, e.Tool, colSurface, colTextSec)
				}
				ui.Box(c).Grow(1)
				if e.JobID != "" {
					miniIconBtn(c, "audit-job-"+e.JobID+"-"+fmt.Sprint(idx), icoTasks, "查看任务 "+shortID(e.JobID), colAccent, "跳转到任务详情（"+e.JobID+"）", func() {
						a.openJob(e.JobID)
					})
				}
			})
			if e.Detail != "" {
				ui.Text(c, e.Detail).FontSize(11).TextColor(colTextBody).Selectable().MaxLines(3)
			}
			if e.Reason != "" {
				ui.Text(c, "原因："+e.Reason).FontSize(11).TextColor(func() ui.Color {
					if isDanger {
						return colDangerText
					}
					return colTextSec
				}()).Selectable().MaxLines(3)
			}
			if e.JobID != "" {
				ui.Text(c, "job_id: "+e.JobID).FontSize(10).Font("monospace").TextColor(colTextMuted).Selectable()
			}
		})
}

func shortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:8] + "…" + id[len(id)-4:]
}

var _ = strings.TrimSpace
