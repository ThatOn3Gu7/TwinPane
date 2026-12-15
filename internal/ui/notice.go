package ui

import (
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/ThatOn3Gu7/TwinPane/internal/fsys"
	"github.com/ThatOn3Gu7/TwinPane/internal/theme"
)

// Notifications
//
// A notification is a small, self-erasing pop-up in the bottom-right corner of
// the content area that reports the outcome of something the user asked for:
//
//	╭─ ✓ Copy completed ─────────────────────────╮
//	│ Copied 61 files, 16 folders                │
//	│ → /mnt/backup/photos                       │
//	╰━━━━━━━━━━━━━━━━━━━━━━━━────────────────────╯
//
// The heading is a short name for the operation and its outcome ("Copy
// completed", "Delete partially completed", "Extract cancelled") and the box
// underneath carries the result message and its details. It is deliberately not
// a dialog: it takes no keys, it never blocks the panels, and it goes away by
// itself.
//
// Which messages become notifications, and which stay in the status line:
//
//   - the pop-up reports every message that is an answer to something that
//     happened: a file operation, an archive extract or compress, a cloud
//     operation, a rename, a new file, a bookmark, an open/share, a finished
//     edit, a folder-size scan, a directory plan, a cleared task list, the
//     reload of keybinding.json, the focus toggle, and every refusal or failure
//     ("nothing to copy: put the cursor on an item", "Google Drive: no such
//     host"). All of them go through noteStatus;
//   - the status line keeps state that is read while working and changes all the
//     time: progress ("Checking copy…", "Scanning folder sizes…"), mode and
//     state notes ("sort by name", "hidden: shown", "preview pane on"),
//     navigation ("back to /home/me", "found src/main.go"), filter labels and
//     selection counts. All of them go through setStatusRow.
//
// The split is compile-enforced: setStatus/setStatusLevel no longer exist, so a
// new message has to pick a surface by calling one of the two. A message that
// is a result is never written in the row, and the row is never a second copy of
// the pop-up: one outcome is one message, wherever the user happens to look.
// Retrying a failing action therefore replaces the box rather than leaving the
// previous attempt under it — the bug that made two attempts read as three
// messages.
//
// The choice does not depend on the terminal's size: a result pops up on a wide
// screen just as on a narrow one, and the box shrinks to three rows before it
// gives up. Only when the screen cannot hold a legible box at all (the
// "terminal too small" screen, or a dialog, which draws above everything) does
// the row keep the text, and then it is the only place it appears.
//
// The row is one line and cuts silently, so a *row* message that is wider than
// the row is raised in a notification instead (noteLongStatus): the whole text
// is worth more than the row's leftover cells.
//
// Only one notification is shown at a time and a newer result replaces an older
// one, so a burst of operations cannot stack up; repeating the very same result
// restarts its countdown instead of flickering. The countdown pauses while a
// modal dialog is open (the pop-up is not drawn there either), so a result
// cannot expire unseen behind a prompt.
//
// A tap brings the pop-up into focus: it stops counting down and stays until
// Esc or a tap elsewhere, so a long message can be read at leisure. A tap
// elsewhere releases it and the countdown carries on from where it stopped. A
// message that did not fit the small box — more than a few wrapped lines —
// grows when it is focused: the heading widens (up to noticeWideWidth) and the
// box uses the height it needs, so tapping an error shows all of it instead of
// the first lines and "…".

const (
	// noticeLife is the default lifetime of a notification; the settings
	// screen's duration (a.noticeDur) overrides it per session.
	noticeLife = 4 * time.Second
	// noticeTick is the countdown frame. The bar drains by width/50 per frame,
	// which reads as a smooth sweep rather than a jumping number.
	noticeTick = 80 * time.Millisecond
	// noticeMaxWidth bounds the pop-up so it stays a corner note on wide
	// terminals instead of becoming a banner.
	noticeMaxWidth = 46
	// noticeWideWidth is how wide a focused notification may become: the whole
	// message has to be readable, and a narrow column turns a paragraph into a
	// tower of lines that no terminal is tall enough to show.
	noticeWideWidth = 84
	// noticeMaxBody is how many body lines the unfocused box spends on its
	// message before it gives up and shows "…". The rest is one tap away, and
	// the task list or the activity log keep the whole record.
	noticeMaxBody = 5
)

// noticeKind selects the colours, the border and the icon of a notification.
type noticeKind int

const (
	noticeInfo noticeKind = iota
	noticeOK
	noticeWarn
	noticeErr
)

// notice is one pop-up.
type notice struct {
	seq  int // identifies the countdown that belongs to this notice
	kind noticeKind
	head string   // short heading: operation and outcome ("Copy completed")
	msg  string   // what happened ("Copied 61 files, 16 folders")
	body []string // optional context (destination, details, hint)
	task int      // task a focused tap opens (0 = the pop-up only reports)

	// pinned is set once the user taps the pop-up: the countdown stops and the
	// notification stays until Esc or a tap outside, so a result can be read
	// without racing the timer.
	pinned bool

	total time.Duration // countdown length, for the drain line in the border
	left  time.Duration
}

// noticeTickMsg advances the countdown of one notice.
type noticeTickMsg struct{ seq int }

// noticeIcon is the one-cell indicator prefixed to the heading. Shape carries
// the kind even where colours are unavailable.
func noticeIcon(k noticeKind) string {
	switch k {
	case noticeOK:
		return "✓"
	case noticeWarn:
		return "!"
	case noticeErr:
		return "✕"
	}
	return "ℹ"
}

// noticeWord is the heading fallback for messages too long to fit there.
func noticeWord(k noticeKind) string {
	switch k {
	case noticeOK:
		return "Done"
	case noticeWarn:
		return "Warning"
	case noticeErr:
		return "Error"
	}
	return "Note"
}

// noticeStyle is the border/heading style of a kind.
func noticeStyle(th theme.Theme, k noticeKind) lipgloss.Style {
	switch k {
	case noticeOK:
		return th.NoticeOK
	case noticeWarn:
		return th.NoticeWarn
	case noticeErr:
		return th.NoticeErr
	}
	return th.NoticeInfo
}

// operationHeading names a finished operation after its outcome, so the
// heading stays short while the message inside the box carries the numbers:
// "Copy completed", "Delete partially completed", "Extract cancelled". A
// failure that still did some work reads as partial, not as a flat failure.
func operationHeading(op string, failed, canceled, partial bool) string {
	switch {
	case canceled:
		return op + " cancelled"
	case failed && !partial:
		return op + " failed"
	case failed || partial:
		return op + " partially completed"
	}
	return op + " completed"
}

// notify shows a notification: head is the short heading, msg the result
// message, and body holds optional extra lines. The renderer wraps and caps
// them.
func (a *App) notify(kind noticeKind, head, msg string, body ...string) {
	if a.quitting || (head == "" && msg == "") {
		return
	}
	if n := a.notice; n != nil && n.kind == kind && n.head == head && n.msg == msg &&
		strings.Join(n.body, "\n") == strings.Join(body, "\n") {
		// The same result again (a repeated action): keep the pop-up where it
		// is and restart its countdown instead of flickering.
		n.left = n.total
		return
	}
	lines := make([]string, 0, len(body))
	for _, line := range body {
		if line != "" {
			lines = append(lines, line)
		}
	}
	a.noticeSeq++
	a.notice = &notice{
		seq: a.noticeSeq, kind: kind, head: head, msg: msg,
		body:  lines,
		total: a.noticeDur, left: a.noticeDur,
	}
}

// result reports the outcome of a finished action with a status level. It is
// the notification counterpart of setStatusLevel: call it where the message
// describes what happened, and leave setStatusLevel for progress, prompts and
// guidance. head names the operation and its outcome ("Copy completed"); msg is
// the result itself, which the box shows in full.
func (a *App) result(lvl int, head, msg string, body ...string) {
	a.notify(resultKind(lvl), head, msg, body...)
}

// taskResult reports the outcome of a finished background task. Tapping the
// notification opens the task list, where the full details are kept.
func (a *App) taskResult(s *opSession, lvl int, head, msg string, body ...string) {
	if s != nil && a.live != nil && a.live.id == s.id {
		// The live progress window is already showing this result; a pop-up on
		// top of it would only repeat what the user is reading.
		return
	}
	a.result(lvl, head, msg, body...)
	if s != nil && a.notice != nil {
		a.notice.task = s.id
	}
}

func resultKind(lvl int) noticeKind {
	switch lvl {
	case lvlOK:
		return noticeOK
	case lvlWarn:
		return noticeWarn
	case lvlErr:
		return noticeErr
	}
	return noticeInfo
}

// notifyBackground shows the notification for a task that just went to the
// background: what is running, how far it is, and that "t" shows the rest.
func (a *App) notifyBackground(s *opSession) {
	if s == nil {
		return
	}
	a.notify(noticeInfo, capitalize(s.title)+" in the background", noticeBody(s), noticeTaskHint)
	if a.notice != nil {
		a.notice.task = s.id
	}
}

// detailsBody turns the first few detail lines of a finished task into
// notification body lines: the pop-up stays small and points at the task list
// for the rest.
func detailsBody(details []string) []string {
	const maxLines = 2
	out := make([]string, 0, maxLines+1)
	for i, d := range details {
		if i == maxLines {
			out = append(out, "… and "+strconv.Itoa(len(details)-maxLines)+" more in the task list (t)")
			break
		}
		out = append(out, fsys.SanitizeName(d))
	}
	return out
}

// formatPercent renders a progress fraction the way notifications and the task
// table do ("29%").
func formatPercent(frac float64) string {
	return strconv.Itoa(int(frac*100+0.5)) + "%"
}

// formatItems renders "1284/4310 items".
func formatItems(done, total int) string {
	return strconv.Itoa(done) + "/" + strconv.Itoa(total) + " items"
}

// noticeTaskHint is the second line of a background-task notification.
const noticeTaskHint = "t opens the task list"

func noticeBody(s *opSession) string {
	var parts []string
	if s.prog.TotalBytes == 0 && s.prog.TotalItems == 0 && s.est.Items() > 0 {
		// The operation has just started and has not counted anything yet:
		// report what it was estimated to be instead of a made-up 0%.
		parts = append(parts, strings.TrimSuffix(estimateText(s.est), "."))
	} else {
		if frac, known := taskFraction(s); known {
			parts = append(parts, formatPercent(frac))
		}
		if s.prog.TotalBytes > 0 {
			parts = append(parts, taskBytesText(s))
		} else if s.prog.TotalItems > 0 {
			parts = append(parts, formatItems(s.prog.DoneItems, s.prog.TotalItems))
		}
	}
	if s.state == taskWaiting && s.waitingFor != "" {
		parts = append(parts, "waiting for you")
	}
	if len(parts) == 0 {
		parts = append(parts, "starting")
	}
	return strings.Join(parts, " · ")
}

// dismissNotice removes the notification (a key, a tap, or its countdown).
func (a *App) dismissNotice() {
	a.notice = nil
}

// syncNotice keeps the countdown running while a notification is visible and
// returns the command that drives it. It is called at the end of Update, the
// same way the spinner is scheduled, so no call site has to thread a command.
func (a *App) syncNotice(cmd tea.Cmd) tea.Cmd {
	if a.notice == nil {
		a.noticeTicking = false
		return cmd
	}
	if a.noticeTicking {
		return cmd
	}
	if a.noticePaused() {
		return cmd // do not let a result expire while a dialog covers it
	}
	a.noticeTicking = true
	seq := a.notice.seq
	return tea.Batch(cmd, tea.Tick(noticeTick, func(time.Time) tea.Msg {
		return noticeTickMsg{seq: seq}
	}))
}

// noticePaused reports whether the countdown has to wait. The pop-up is not
// drawn over a modal dialog or while the editor owns the terminal, so its time
// must not run out there either; a focused notification waits for the user to
// release it.
func (a *App) noticePaused() bool {
	if a.dialog != nil || a.editing || a.width <= 0 {
		// Nothing is drawn over a dialog, and before the first size message
		// there is no corner to draw in: the time must not run out unseen.
		return true
	}
	return a.notice != nil && a.notice.pinned
}

// noticeAdvance applies one countdown frame and reports whether the notice is
// still alive.
func (a *App) noticeAdvance(msg noticeTickMsg) bool {
	n := a.notice
	a.noticeTicking = false
	if n == nil || n.seq != msg.seq {
		return n != nil
	}
	if a.noticePaused() {
		return true
	}
	n.left -= noticeTick
	if n.left <= 0 {
		a.dismissNotice()
		return false
	}
	return true
}

// ---- rendering ------------------------------------------------------------------

// noticeBox builds the pop-up: a short heading with the kind's icon and colour
// in the top border, then the result message and its details inside the box.
// The countdown is drawn into the bottom border, as a heavy line that drains
// towards the left, so the pop-up needs no extra row for it and stays small.
// Width is the box width including its border.
func (a *App) noticeBox(width int) []string {
	return a.noticeBoxWithin(width, 0)
}

// noticeContent wraps what the pop-up has to say for a box of the given width
// (its border included): the message, which is the content, and the details
// under it, which are dimmed context. A focused pop-up also gets its footer
// hint here, because the focus hint explains why the box is not going away.
func (a *App) noticeContent(n *notice, width int) (body, hint []string) {
	th := a.theme
	inner := width - 2
	for _, part := range wrapText(n.msg, inner-2) {
		body = append(body, th.DialogText.Render(part))
	}
	for _, line := range n.body {
		for _, part := range wrapText(line, inner-2) {
			body = append(body, th.DialogHint.Render(part))
		}
	}
	if n.pinned {
		// Esc only closes the pop-up where it means nothing else; elsewhere the
		// hint just names the gesture that always works.
		text := noticePinnedHint
		if !a.noticeEscDismisses() {
			text = noticePinnedHintNoEsc
		}
		for _, part := range wrapText(text, inner-2) {
			hint = append(hint, th.DialogHint.Render(part))
		}
	}
	return body, hint
}

// noticeWidth is the box width for the current notification: a corner note
// while it counts down, and a wider box once it has been focused and its
// message needed more lines than the note is allowed to spend (noticeMaxBody).
// Widening only wins when it actually saves lines, so a short message does not
// jump across the screen because it was tapped.
func (a *App) noticeWidth() int {
	w := min(noticeMaxWidth, a.width-4)
	n := a.notice
	if n == nil || !n.pinned {
		return w
	}
	body, _ := a.noticeContent(n, w)
	if len(body) <= noticeMaxBody {
		return w
	}
	wide := min(noticeWideWidth, a.width-4)
	if wide <= w {
		return w
	}
	if wrapped, _ := a.noticeContent(n, wide); len(wrapped) < len(body) {
		return wide
	}
	return w
}

// noticeBoxWithin is noticeBox limited to maxLines rows. A short terminal gets
// the heading and the countdown first and loses body lines, so the pop-up is
// always drawn whole instead of disappearing when the content area is small.
func (a *App) noticeBoxWithin(width, maxLines int) []string {
	n := a.notice
	if n == nil || width < 16 {
		return nil
	}
	th := a.theme
	st := noticeStyle(th, n.kind)
	inner := width - 2
	icon := noticeIcon(n.kind)

	// The heading names the operation, not the result: it stays short enough
	// for the border at any width, and noticeTop truncates it with an ellipsis
	// when even that does not fit.
	head := n.head
	if head == "" {
		head = noticeWord(n.kind)
	}
	body, hint := a.noticeContent(n, width)
	// Keep the pop-up small while it counts down: the task list and the
	// activity log have the full record, and the whole message is one tap
	// away. A focused pop-up spends the room it needs instead.
	if !n.pinned && len(body) > noticeMaxBody {
		body = body[:noticeMaxBody]
		body[noticeMaxBody-1] = th.DialogHint.Render("…")
	}
	if maxLines > 0 {
		// The heading and the bottom border are fixed rows; body lines give way
		// to the focus hint, which explains why the pop-up is not going away.
		room := maxLines - 2 - len(hint)
		if room < 0 {
			room = 0
		}
		if room < len(body) {
			body = body[:room]
			if room > 1 {
				// Mark the cut, but never spend the only line on the mark.
				body[room-1] = th.DialogHint.Render("…")
			}
		}
	}

	lines := make([]string, 0, len(body)+len(hint)+2)
	lines = append(lines, noticeTop(st, icon+" "+head, width))
	for _, line := range body {
		lines = append(lines, st.Render("│")+" "+fitWidth(line, inner-2)+" "+st.Render("│"))
	}
	for _, line := range hint {
		lines = append(lines, st.Render("│")+" "+fitWidth(line, inner-2)+" "+st.Render("│"))
	}
	frac := 0.0
	if n.total > 0 {
		frac = float64(n.left) / float64(n.total)
	}
	lines = append(lines, noticeBottom(st, th.ProgressEmpty, frac, width))
	return lines
}

// noticePinnedHint is the footer of a focused notification.
const (
	noticePinnedHint      = "pinned — Esc closes, tap outside resumes"
	noticePinnedHintNoEsc = "pinned — tap outside resumes"
)

// noticeTop draws the heading row "╭─ ✓ Copy completed ───╮".
func noticeTop(st lipgloss.Style, head string, width int) string {
	inner := width - 2
	text := " " + head + " "
	maxW := inner - 2 // leave a dash on both sides of the heading
	if ansi.StringWidth(text) > maxW {
		text = ansi.Truncate(text, max(0, maxW), "…")
	}
	fill := inner - 1 - ansi.StringWidth(text)
	if fill < 1 {
		fill = 1
	}
	return st.Render("╭─") + st.Bold(true).Render(text) + st.Render(strings.Repeat("─", fill)+"╮")
}

// noticeBottom draws the closing border with the countdown inside it: the time
// left is a heavy line that shrinks towards the left, so the pop-up visibly
// runs out just before it closes without spending a row of its own on a bar.
func noticeBottom(st, empty lipgloss.Style, frac float64, width int) string {
	inner := width - 2
	filled := int(frac*float64(inner) + 0.5)
	filled = max(0, min(inner, filled))
	return st.Render("╰") + st.Render(strings.Repeat("━", filled)) +
		empty.Render(strings.Repeat("─", inner-filled)) +
		st.Render("╯")
}

// noticeRect is where the pop-up is drawn: the corner of the content area
// selected by the notification-corner setting (default bottom-right, just
// above the status line). ok is false when there is no room for a legible
// box.
func (a *App) noticeRect() (x, y, w, h int, ok bool) {
	if a.notice == nil || !a.noticeVisible() {
		return 0, 0, 0, 0, false
	}
	w = a.noticeWidth()
	if w < 16 {
		return 0, 0, 0, 0, false
	}
	if a.width < minWidth || a.height < minHeight {
		return 0, 0, 0, 0, false // the "terminal too small" screen owns the view
	}
	// title + status + hint rows belong to the chrome, and a screen that keeps
	// its own instructions at the bottom of its body keeps those too.
	areaH := a.height - 3 - a.noticeReservedRows()
	if areaH < 4 {
		// Three rows are the smallest box worth drawing (a heading, one line
		// and the countdown); below that the status line carries the message.
		return 0, 0, 0, 0, false
	}
	box := a.noticeBoxWithin(w, areaH-1)
	if len(box) == 0 || len(box)+1 > areaH {
		return 0, 0, 0, 0, false
	}
	x, y = a.width-w-1, 1+areaH-len(box) // x, y are the named returns
	switch a.noticeCorner {
	case "bl":
		x = 1
	case "tr":
		y = 1
	case "tl":
		x, y = 1, 1
	}
	return x, y, w, len(box), true
}

// noticeReservedRows is how many rows at the bottom of the content area belong
// to the screen itself and have to stay readable under a pop-up. The bulk
// rename screen closes with the row under the cursor, its key hints and the
// "nothing is renamed until you confirm" line, and a notification that covered
// them would hide the one thing that screen asks the user to remember.
func (a *App) noticeReservedRows() int {
	if a.bulk != nil {
		return 3
	}
	return 0
}

// noticeVisible reports whether anything is drawn on the screen that a
// notification may appear over. A modal dialog owns the screen and the
// keyboard, so a pop-up waits behind it; the editor owns the terminal, so
// there is nothing to draw at all.
func (a *App) noticeVisible() bool {
	return !a.quitting && !a.editing && a.dialog == nil
}

// withNotice places the notification over the screen it was given.
func (a *App) withNotice(screen string) string {
	x, y, w, h, ok := a.noticeRect()
	if !ok {
		return screen
	}
	box := a.noticeBoxWithin(w, h)
	if len(box) != h {
		return screen
	}
	lines := strings.Split(screen, "\n")
	for i, bl := range box {
		row := y + i
		if row < 0 || row >= len(lines) {
			continue
		}
		lines[row] = ansi.Cut(lines[row], 0, x) + bl + ansi.Cut(lines[row], x+w, a.width)
	}
	return strings.Join(lines, "\n")
}

// noticeAt reports whether (x, y) is inside the drawn notification.
func (a *App) noticeAt(x, y int) bool {
	nx, ny, w, h, ok := a.noticeRect()
	if !ok {
		return false
	}
	return x >= nx && x < nx+w && y >= ny && y < ny+h
}

// noticeEscDismisses reports whether Esc is free to dismiss the notification:
// only on the plain browsing screen, where Esc has no other meaning. Overlays,
// the task list, the live progress window and dialogs keep their own Esc
// behaviour, and so does the panel itself: Esc cancels a running load or leaves
// an archive, and a corner note must never take those away.
func (a *App) noticeEscDismisses() bool {
	if a.dialog != nil || a.quitting || a.editing || a.showHelp || a.showSettings ||
		a.tasks.showing || a.actView != nil || a.live != nil || a.viewer != nil ||
		a.search != nil || a.advancedSearch != nil || a.bulk != nil ||
		a.folderSize != nil || a.comparison != nil || a.props != nil {
		return false
	}
	if p := a.ActivePanel(); p != nil && (p.InArchive() || p.Loading()) {
		return false
	}
	// Running tasks do not hold Esc hostage: Esc no longer stops them (it never
	// does — see handleKey), so dismissing the note is the only thing it can
	// mean here, and it is what the user reaches for right after leaving a
	// progress window that reported itself.
	return true
}

// tapNotice handles a tap on the notification. The first tap brings it into
// focus: the countdown stops, so it stays long enough to be read, and only Esc
// or a tap outside takes it away. A tap on a focused notification that
// describes a task opens that task, which is what a single tap used to do.
func (a *App) tapNotice() tea.Cmd {
	n := a.notice
	if n == nil {
		return nil
	}
	if !n.pinned {
		n.pinned = true
		return nil
	}
	if n.task == 0 {
		return nil // already focused; Esc or a tap outside closes it
	}
	a.dismissNotice()
	a.openTasks()
	if a.tasks.get(n.task) != nil {
		a.tasks.selected = n.task
	}
	return nil
}

// unpinNotice releases a focused notification: its countdown carries on from
// where it stopped rather than starting over.
func (a *App) unpinNotice() {
	if n := a.notice; n != nil {
		n.pinned = false
	}
}
