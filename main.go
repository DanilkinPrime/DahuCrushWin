package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-gui/goui/core/geometry"
	"github.com/golang-gui/goui/gui"
	"github.com/golang-gui/goui/layout"
	"github.com/golang-gui/goui/platform/graphics"
	"github.com/golang-gui/goui/style"
	"github.com/golang-gui/goui/theme/modern"
	"github.com/golang-gui/goui/ui"
)

const (
	appID    = "com.dahuacrush.desktop"
	windowID = "main"
)

type CameraTextConfig struct {
	Channel string   `json:"channel"`
	Lines   []string `json:"lines"`
}

type appConfig struct {
	CameraTextConfig
	BackgroundRGB [3]int `json:"background_rgb"`
	GradientRGB   [3]int `json:"gradient_rgb"`
	Gradient      bool   `json:"gradient_enabled"`
}

type appState struct {
	app ui.App

	page   string
	status string
	log    string

	ipFile      string
	ipThreads   string
	ipPort      string
	ipFilter    string
	includeFull bool
	ipRunning   bool
	ipCancel    context.CancelFunc

	cloudFile    string
	cloudWorkers string
	cloudRPS     string
	fixCam       bool
	textCam      bool
	snapCam      bool
	cloudRunning bool
	cloudCancel  context.CancelFunc

	cameraChannel string
	cameraLines   string
	bgRGB         [3]string
	grRGB         [3]string
	gradient      bool

	editorModel *ui.TextModel
	textModel   *ui.TextModel

	snapshots        []P2PScanResult
	selectedSnapshot *P2PScanResult
	mu               sync.Mutex
	cfg              appConfig
	cfgPath          string
}

func main() {
	s := newAppState()
	if err := ui.Run(appID, s.build); err != nil {
		panic(err)
	}
}

func newAppState() *appState {
	cfg := loadAppConfig()
	s := &appState{
		page:          "menu",
		status:        "Ожидание",
		ipThreads:     "50",
		ipPort:        "37777",
		ipFilter:      "PAG, PAZ, PAJ",
		cloudWorkers:  "200",
		cloudRPS:      "500",
		fixCam:        true,
		textCam:       true,
		snapCam:       true,
		cameraChannel: cfg.Channel,
		cameraLines:   strings.Join(cfg.Lines, "\n"),
		gradient:      cfg.Gradient,
		cfg:           cfg,
		cfgPath:       configPath(),
		editorModel:   ui.NewTextModel(""),
		textModel:     ui.NewTextModel(""),
	}
	if s.cameraChannel == "" {
		s.cameraChannel = "DahuCrush"
	}
	if cfg.BackgroundRGB == [3]int{} {
		cfg.BackgroundRGB = [3]int{20, 20, 25}
	}
	if cfg.GradientRGB == [3]int{} {
		cfg.GradientRGB = [3]int{35, 75, 125}
	}
	for i := range s.bgRGB {
		s.bgRGB[i] = strconv.Itoa(cfg.BackgroundRGB[i])
		s.grRGB[i] = strconv.Itoa(cfg.GradientRGB[i])
	}
	return s
}

func configPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "dahucrush-settings.json"
	}
	return filepath.Join(dir, "DahuCrush", "settings.json")
}

func loadAppConfig() appConfig {
	cfg := appConfig{CameraTextConfig: CameraTextConfig{Channel: "DahuCrush", Lines: []string{"kitchen", "this room good"}}, BackgroundRGB: [3]int{20, 20, 25}, GradientRGB: [3]int{35, 75, 125}, Gradient: true}
	data, err := os.ReadFile(configPath())
	if err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	return cfg
}

func (s *appState) saveConfig() {
	s.cameraChannel = limitRunes(strings.TrimSpace(s.cameraChannel), 32)
	s.cameraLines = strings.Join(splitLines(s.cameraLines, 5, 22), "\n")
	s.cfg.Channel = s.cameraChannel
	s.cfg.Lines = splitLines(s.cameraLines, 5, 22)
	s.cfg.Gradient = s.gradient
	for i := 0; i < 3; i++ {
		s.cfg.BackgroundRGB[i] = parseRGB(s.bgRGB[i])
		s.cfg.GradientRGB[i] = parseRGB(s.grRGB[i])
	}
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		s.setStatus("Ошибка настроек: " + err.Error())
		return
	}
	if err = os.MkdirAll(filepath.Dir(s.cfgPath), 0755); err == nil {
		err = os.WriteFile(s.cfgPath, data, 0600)
	}
	if err != nil {
		s.setStatus("Не удалось сохранить настройки: " + err.Error())
	} else {
		s.setStatus("Настройки сохранены")
	}
}

func parseRGB(value string) int {
	v, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || v < 0 || v > 255 {
		return 50
	}
	return v
}

func splitLines(value string, maxLines, maxChars int) []string {
	value = strings.ReplaceAll(value, "\r", "")
	parts := strings.Split(value, "\n")
	if len(parts) > maxLines {
		parts = parts[:maxLines]
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		r := []rune(part)
		if len(r) > maxChars {
			part = string(r[:maxChars])
		}
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (s *appState) build(app ui.App) ui.RootView {
	s.app = app
	accent := color.NRGBA{
		R: uint8(parseRGB(s.grRGB[0])),
		G: uint8(parseRGB(s.grRGB[1])),
		B: uint8(parseRGB(s.grRGB[2])),
		A: 255,
	}
	content := s.buildPage()
	background := color.NRGBA{R: uint8(parseRGB(s.bgRGB[0])), G: uint8(parseRGB(s.bgRGB[1])), B: uint8(parseRGB(s.bgRGB[2])), A: 255}
	gradientEnd := color.NRGBA{R: uint8(parseRGB(s.grRGB[0])), G: uint8(parseRGB(s.grRGB[1])), B: uint8(parseRGB(s.grRGB[2])), A: 255}
	backgroundPaint := ui.DrawingArea(func(p gui.Painter, size geometry.Size) {
		brush := graphics.Brush(graphics.ColorOf(background))
		if s.gradient {
			brush = graphics.LinearGradient{Start: geometry.Point{X: 0, Y: 0}, End: geometry.Point{X: 0, Y: size.Height}, StartColor: graphics.ColorOf(background), EndColor: graphics.ColorOf(gradientEnd)}
		}
		p.FillRect(geometry.Rect(0, 0, size.Width, size.Height), brush)
	}).MinSize(620, 520)
	windowContent := ui.Overlay(backgroundPaint, ui.OverlayItem(content).Fill(true))
	window := ui.Window(windowID).
		Title("Android IronScan GUI").
		Size(920, 760).
		MinSize(620, 520).
		Center(true).
		Appearance(ui.WindowAppearanceDark).
		OnDestroy(func() {
			if s.ipCancel != nil {
				s.ipCancel()
			}
			if s.cloudCancel != nil {
				s.cloudCancel()
			}
		}).
		Content(windowContent)
	options := modern.Options{Dark: true, AccentColor: accent, FontFamily: app.Settings().FontFamily(), FontSize: 14}
	rules := modern.Rules(options)
	rules = append(rules, style.Name("window").BackgroundColor(background))
	return ui.Root().StyleSheet(style.Sheet(rules...)).Windows(window)
}

func (s *appState) buildPage() ui.View {
	header := ui.HBox(
		ui.Label("DahuCrush").Style("heading"),
		ui.Button("Главная").OnClick(func() { s.page = "menu"; s.app.RequestUpdate() }),
		ui.Button("Настройки").OnClick(func() { s.page = "settings"; s.app.RequestUpdate() }),
	).Spacing(10).Padding(10)
	var body ui.View
	switch s.page {
	case "ip":
		body = s.buildIPPage()
	case "p2p":
		body = s.buildP2PPage()
	case "editor":
		body = s.buildEditorPage()
	case "settings":
		body = s.buildSettingsPage()
	case "snapshot":
		body = s.buildSnapshotPage()
	default:
		body = s.buildMenuPage()
	}
	return ui.VBox(header, ui.ScrollView(body).Direction(ui.ScrollVertical)).Spacing(8).Padding(12).CrossAlign(layout.CrossStretch)
}

func (s *appState) buildMenuPage() ui.View {
	return ui.VBox(
		ui.Label("DahuCrush").Style("heading"),
		ui.Label("Инструменты проверки и работы с камерами"),
		ui.Button("1. Круш камер / P2P").OnClick(func() { s.page = "p2p"; s.app.RequestUpdate() }),
		ui.Button("2. Скан префиксов из IP").OnClick(func() { s.page = "ip"; s.app.RequestUpdate() }),
		ui.Button("3. Редактор текста").OnClick(func() { s.page = "editor"; s.app.RequestUpdate() }),
		ui.Label(s.status),
	).Spacing(14).Padding(20).CrossAlign(layout.CrossStretch)
}

func textField(label, value, placeholder string, changed func(string)) ui.View {
	return ui.VBox(ui.Label(label), ui.TextInput().Text(value).Placeholder(placeholder).OnText(changed)).Spacing(4)
}

func (s *appState) buildIPPage() ui.View {
	return ui.VBox(
		ui.Label("Скан префиксов из айпи").Style("heading"),
		ui.Label("Исходный файл: "+displayPath(s.ipFile)),
		ui.Button("Выбрать TXT с IP").OnClick(s.chooseIPFile),
		textField("Потоки (1–1000)", s.ipThreads, "50", func(v string) { s.ipThreads = v }),
		textField("Порт по умолчанию", s.ipPort, "37777", func(v string) { s.ipPort = v }),
		textField("Фильтр моделей", s.ipFilter, "PAG, PAZ, PAJ; пусто = все", func(v string) { s.ipFilter = v }),
		ui.Button("Добавлять полные серийники: "+yesNo(s.includeFull)).OnClick(func() { s.includeFull = !s.includeFull; s.app.RequestUpdate() }),
		ui.Button(ipButtonText(s.ipRunning)).Style(modern.Primary).OnClick(s.startIPScan),
		ui.Label(s.status),
		ui.Label("Логи"),
		ui.ScrollView(ui.TextView().Model(s.textModel).ReadOnly(true)).Direction(ui.ScrollVertical).MinHeight(180),
	).Spacing(10).CrossAlign(layout.CrossStretch)
}

func (s *appState) buildP2PPage() ui.View {
	items := []ui.View{
		ui.Label("Круш камер").Style("heading"),
		ui.Label("Исходный файл: " + displayPath(s.cloudFile)),
		ui.Button("Выбрать TXT").OnClick(s.chooseCloudFile),
		textField("Воркеры", s.cloudWorkers, "200", func(v string) { s.cloudWorkers = v }),
		textField("Лимит RPS", s.cloudRPS, "500", func(v string) { s.cloudRPS = v }),
		ui.Button("Фикс камеры: " + yesNo(s.fixCam)).OnClick(func() { s.fixCam = !s.fixCam; s.app.RequestUpdate() }),
		ui.Button("Кастомный OSD-текст: " + yesNo(s.textCam)).OnClick(func() { s.textCam = !s.textCam; s.app.RequestUpdate() }),
		ui.Button("Снапшоты: " + yesNo(s.snapCam)).OnClick(func() { s.snapCam = !s.snapCam; s.app.RequestUpdate() }),
		ui.Button(cloudButtonText(s.cloudRunning)).Style(modern.Primary).OnClick(s.startCloudScan),
		ui.Label(s.status),
		ui.Label("Логи"),
		ui.ScrollView(ui.TextView().Model(s.textModel).ReadOnly(true)).Direction(ui.ScrollVertical).MinHeight(160),
		ui.HBox(ui.Label(fmt.Sprintf("Камер со снимками: %d", len(s.snapshots))), ui.Button("Очистить снапы").OnClick(func() { s.snapshots = nil; s.app.RequestUpdate() })),
	}
	for i, snapshot := range s.snapshots {
		res := snapshot
		card := ui.VBox(
			ui.Image(res.Snapshot).ContentSize(260, 150),
			ui.Label(getCameraType(res.Serial)+" — "+res.Serial),
			ui.Label(res.Details).WrapMode(ui.WrapWordChar),
			ui.Button("Просмотр").OnClick(func() { s.selectedSnapshot = &res; s.page = "snapshot"; s.app.RequestUpdate() }),
			ui.HBox(
				ui.Button("Копировать SN").OnClick(func() { _ = s.app.Clipboard().SetText(res.Serial); s.addLog("SN скопирован: " + res.Serial) }),
				ui.Button("Сохранить PNG").OnClick(func() { s.saveSnapshot(res) }),
			),
		).Spacing(6).Padding(8)
		items = append(items, ui.Label(fmt.Sprintf("Снимок %d", i+1)), card)
	}
	return ui.VBox(items...).Spacing(10).CrossAlign(layout.CrossStretch)
}

func (s *appState) buildSnapshotPage() ui.View {
	if s.selectedSnapshot == nil || s.selectedSnapshot.Snapshot == nil {
		return ui.VBox(ui.Label("Снимок недоступен"), ui.Button("Назад").OnClick(func() { s.page = "p2p"; s.app.RequestUpdate() }))
	}
	res := *s.selectedSnapshot
	return ui.VBox(
		ui.Label("Просмотр снимка").Style("heading"),
		ui.Image(res.Snapshot).ContentSize(760, 440),
		ui.Label("SN: "+res.Serial),
		ui.Label("Инфо: "+res.Details).WrapMode(ui.WrapWordChar),
		ui.HBox(
			ui.Button("Копировать SN").OnClick(func() { _ = s.app.Clipboard().SetText(res.Serial) }),
			ui.Button("Сохранить PNG").OnClick(func() { s.saveSnapshot(res) }),
			ui.Button("Назад").OnClick(func() { s.page = "p2p"; s.app.RequestUpdate() }),
		),
	).Spacing(10).CrossAlign(layout.CrossStretch)
}

func (s *appState) buildEditorPage() ui.View {
	return ui.VBox(
		ui.Label("Редактор текста").Style("heading"),
		ui.TextView().Model(s.editorModel).WrapMode(ui.WrapWordChar).MinHeight(360),
		ui.HBox(
			ui.Button("Импорт TXT").OnClick(s.importText),
			ui.Button("Скачать TXT").Style(modern.Primary).OnClick(s.exportText),
		),
	).Spacing(10).CrossAlign(layout.CrossStretch)
}

func (s *appState) buildSettingsPage() ui.View {
	return ui.VBox(
		ui.Label("Настройки").Style("heading"),
		ui.Label("Фон RGB (R, G, B)"),
		ui.HBox(textField("R", s.bgRGB[0], "20", func(v string) { s.bgRGB[0] = v }), textField("G", s.bgRGB[1], "20", func(v string) { s.bgRGB[1] = v }), textField("B", s.bgRGB[2], "25", func(v string) { s.bgRGB[2] = v })),
		ui.Label("Цвет акцента / второй цвет градиента RGB"),
		ui.HBox(textField("R", s.grRGB[0], "35", func(v string) { s.grRGB[0] = v }), textField("G", s.grRGB[1], "75", func(v string) { s.grRGB[1] = v }), textField("B", s.grRGB[2], "125", func(v string) { s.grRGB[2] = v })),
		ui.Button("Градиент: "+yesNo(s.gradient)).OnClick(func() { s.gradient = !s.gradient; s.saveConfig(); s.app.RequestUpdate() }),
		ui.Label("Имя канала (до 32 символов)"),
		ui.TextInput().Text(s.cameraChannel).Placeholder("DahuCrush").OnText(func(v string) { s.cameraChannel = limitRunes(v, 32) }),
		ui.Label("Кастомный текст — до 5 строк по 22 символа"),
		ui.TextView().Text(s.cameraLines).WrapMode(ui.WrapWordChar).MinHeight(120).OnText(func(v string) { s.cameraLines = v }),
		ui.Button("Сохранить настройки").Style(modern.Primary).OnClick(func() { s.saveConfig(); s.app.RequestUpdate() }),
		ui.Label("Настройки сохраняются в settings.json в каталоге конфигурации пользователя."),
	).Spacing(10).CrossAlign(layout.CrossStretch)
}

func (s *appState) chooseIPFile() {
	err := s.app.FileDialog().OpenFile(windowID, ui.DialogOptions{Title: "Выбрать файл с IP", Filters: []ui.FileFilter{{Name: "Text files", Extensions: []string{"txt"}}}}, func(files []ui.FileAccess, err error) {
		if err != nil {
			s.setStatus(err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path, pathErr := files[0].LocalPath()
		_ = files[0].Close()
		if pathErr != nil {
			s.setStatus(pathErr.Error())
			return
		}
		s.ipFile = path
		s.setStatus("Выбран файл: " + filepath.Base(path))
		s.app.RequestUpdate()
	})
	if err != nil {
		s.setStatus(err.Error())
	}
}

func (s *appState) chooseCloudFile() {
	err := s.app.FileDialog().OpenFile(windowID, ui.DialogOptions{Title: "Выбрать исходный TXT", Filters: []ui.FileFilter{{Name: "Text files", Extensions: []string{"txt"}}}}, func(files []ui.FileAccess, err error) {
		if err != nil {
			s.setStatus(err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path, pathErr := files[0].LocalPath()
		_ = files[0].Close()
		if pathErr != nil {
			s.setStatus(pathErr.Error())
			return
		}
		s.cloudFile = path
		s.setStatus("Выбран файл: " + filepath.Base(path))
		s.app.RequestUpdate()
	})
	if err != nil {
		s.setStatus(err.Error())
	}
}

func (s *appState) saveDialog(title, defaultName string, done func(string)) {
	err := s.app.FileDialog().SaveFile(windowID, ui.DialogOptions{Title: title, DefaultName: defaultName}, func(files []ui.FileAccess, err error) {
		if err != nil {
			s.setStatus(err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path, pathErr := files[0].LocalPath()
		if pathErr != nil {
			_ = files[0].Close()
			s.setStatus(pathErr.Error())
			return
		}
		go func(access ui.FileAccess) { defer access.Close(); done(path) }(files[0])
	})
	if err != nil {
		s.setStatus(err.Error())
	}
}

func (s *appState) startIPScan() {
	if s.ipRunning {
		if s.ipCancel != nil {
			s.ipCancel()
		}
		s.setStatus("Остановка сканирования...")
		return
	}
	if s.ipFile == "" {
		s.setStatus("Сначала выберите файл с IP")
		return
	}
	data, err := os.ReadFile(s.ipFile)
	if err != nil {
		s.setStatus("Ошибка чтения файла: " + err.Error())
		return
	}
	threads, _ := strconv.Atoi(strings.TrimSpace(s.ipThreads))
	if threads < 1 {
		threads = 50
	}
	if threads > 1000 {
		threads = 1000
	}
	port, _ := strconv.Atoi(strings.TrimSpace(s.ipPort))
	if port < 1 || port > 65535 {
		port = 37777
	}
	var models []string
	for _, p := range strings.Split(s.ipFilter, ",") {
		if p = strings.ToUpper(strings.TrimSpace(p)); p != "" {
			models = append(models, p)
		}
	}
	var targets []string
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, parsed := range ParseTarget(line) {
			parsed = strings.TrimSpace(parsed)
			if parsed == "" {
				continue
			}
			if _, _, e := net.SplitHostPort(parsed); e == nil {
				targets = append(targets, parsed)
			} else {
				targets = append(targets, net.JoinHostPort(parsed, strconv.Itoa(port)))
			}
		}
		_ = i
	}
	if len(targets) == 0 {
		s.setStatus("Валидные IP не найдены")
		return
	}
	includeFull := s.includeFull
	s.saveDialog("Сохранить результаты", "prefixes.txt", func(outPath string) {
		out, e := os.Create(outPath)
		if e != nil {
			s.setStatus("Ошибка создания файла: " + e.Error())
			return
		}
		defer out.Close()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		s.app.Post(func() {
			s.ipCancel = cancel
			s.ipRunning = true
			s.status = fmt.Sprintf("Сканирование %d целей...", len(targets))
			s.app.RequestUpdate()
		})
		var success uint64
		LogHook = func(checked, found, total uint64) {
			pct := 0.0
			if total > 0 {
				pct = float64(checked) * 100 / float64(total)
			}
			s.setStatus(fmt.Sprintf("Прогресс: %.1f%% (%d/%d) | Найдено: %d", pct, checked, total, found))
		}
		opts := Options{Targets: targets, Port: port, Timeout: 2 * time.Second, Concurrency: threads, Retries: 1, Seed: 0}
		scanErr := Run(ctx, opts, func(res Result) {
			if !res.Ok() {
				return
			}
			serialUpper := strings.ToUpper(res.Serial)
			if len(models) > 0 {
				matched := false
				for _, model := range models {
					if strings.Contains(serialUpper, model) {
						matched = true
						break
					}
				}
				if !matched {
					return
				}
			}
			serial := res.Serial
			if !includeFull && len(serial) > 10 {
				serial = serial[:10]
			}
			atomic.AddUint64(&success, 1)
			s.addLog(fmt.Sprintf("[FOUND] %s -> %s (%s)", res.Target, serial, res.Model))
			_, _ = fmt.Fprintln(out, serial)
		})
		wasCanceled := ctx.Err() == context.Canceled
		s.app.Post(func() {
			s.ipRunning = false
			s.ipCancel = nil
			if scanErr != nil && !wasCanceled {
				s.status = "Ошибка: " + scanErr.Error()
			} else if wasCanceled {
				s.status = "Сканирование остановлено"
			} else {
				s.status = fmt.Sprintf("Готово. Найдено устройств: %d", atomic.LoadUint64(&success))
			}
			s.app.RequestUpdate()
		})
	})
}

func (s *appState) startCloudScan() {
	if s.cloudRunning {
		if s.cloudCancel != nil {
			s.cloudCancel()
		}
		s.setStatus("Остановка сканирования...")
		return
	}
	if s.cloudFile == "" {
		s.setStatus("Сначала выберите исходный файл")
		return
	}
	data, err := os.ReadFile(s.cloudFile)
	if err != nil {
		s.setStatus("Ошибка чтения файла: " + err.Error())
		return
	}
	clean := strings.ReplaceAll(string(data), "\r", "")
	var sample string
	valid := 0
	for _, line := range strings.Split(clean, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			valid++
			if sample == "" {
				sample = line
			}
		}
	}
	if valid == 0 {
		s.setStatus("Выбранный файл пуст")
		return
	}
	workers, _ := strconv.Atoi(s.cloudWorkers)
	if workers < 1 {
		workers = 50
	}
	rps, _ := strconv.Atoi(s.cloudRPS)
	if rps < 1 {
		rps = 100
	}
	if len(sample) >= 13 {
		snap, fix, customText := s.snapCam, s.fixCam, s.textCam
		cameraConfig := CameraTextConfig{Channel: s.cameraChannel, Lines: splitLines(s.cameraLines, 5, 22)}
		s.saveDialog("Сохранить P2P результаты", "crushed.txt", func(outPath string) { s.runP2P(clean, outPath, workers, valid, snap, fix, customText, cameraConfig) })
	} else {
		if len(sample) != 10 {
			s.setStatus("Для скана префикса требуется серийник длиной 10 символов")
			return
		}
		s.saveDialog("Сохранить найденные серийники", "serials.txt", func(outPath string) { s.runCloudPrefix(sample, outPath, workers, rps) })
	}
}

func (s *appState) runP2P(fileContent, outPath string, workers, total int, getSnapshots, isFixCam, isTextCam bool, cameraConfig CameraTextConfig) {
	out, err := os.Create(outPath)
	if err != nil {
		s.setStatus("Ошибка создания файла: " + err.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.app.Post(func() {
		s.cloudRunning = true
		s.cloudCancel = cancel
		s.status = "Проверка P2P запущена"
		s.app.RequestUpdate()
	})
	go func() {
		defer out.Close()
		defer cancel()
		defer s.app.Post(func() { s.cloudRunning = false; s.cloudCancel = nil; s.app.RequestUpdate() })
		moduleChan := make(chan P2PScanResult, 100)
		err := StartP2PModuleScan(ctx, strings.NewReader(fileContent), workers, 6*time.Second, moduleChan, getSnapshots, isFixCam, isTextCam, cameraConfig)
		if err != nil {
			s.setStatus("Ошибка модуля: " + err.Error())
			return
		}
		count := 0
		var idx int64
		for res := range moduleChan {
			idx = atomic.AddInt64(&idx, 1)
			if res.Snapshot != nil {
				s.app.Post(func() { s.snapshots = append(s.snapshots, res); s.app.RequestUpdate() })
			}
			if res.Vulnerable {
				count++
				_, _ = fmt.Fprintf(out, "%s;%s;%s\n", res.Serial, res.Status, res.Details)
				s.addLog(fmt.Sprintf("[%s] %s | %s", res.Status, res.Serial, res.Details))
			}
			if idx%10 == 0 || int(idx) == total {
				s.setStatus(fmt.Sprintf("Прогресс: %d/%d | Найдено: %d", idx, total, count))
			}
		}
		if ctx.Err() == context.Canceled {
			s.setStatus("Остановлено пользователем")
		} else {
			s.setStatus(fmt.Sprintf("P2P завершён. Сохранено: %d", count))
		}
	}()
}

func (s *appState) runCloudPrefix(sample, outPath string, workers, rps int) {
	out, err := os.Create(outPath)
	if err != nil {
		s.setStatus("Ошибка создания файла: " + err.Error())
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.app.Post(func() {
		s.cloudRunning = true
		s.cloudCancel = cancel
		s.status = "Сканирование запущено"
		s.app.RequestUpdate()
	})
	go func() {
		defer out.Close()
		defer cancel()
		defer s.app.Post(func() { s.cloudRunning = false; s.cloudCancel = nil; s.app.RequestUpdate() })
		stats, err := ScanCloudPrefix(ctx, sample, workers, rps, func(serial string) {
			_, _ = fmt.Fprintln(out, serial)
			s.addLog("Найдена камера: " + serial)
		}, func(checked, found, total uint64) {
			pct := 0.0
			if total > 0 {
				pct = float64(checked) * 100 / float64(total)
			}
			s.setStatus(fmt.Sprintf("Прогресс: %.1f%% (%d/%d) | Найдено: %d", pct, checked, total, found))
		})
		if ctx.Err() == context.Canceled {
			s.setStatus("Сканирование прервано")
		} else if err != nil {
			s.setStatus("Ошибка: " + err.Error())
		} else {
			s.setStatus(fmt.Sprintf("Готово. Проверено: %d, найдено: %d", stats.TotalSent, stats.TotalHits))
		}
	}()
}

func (s *appState) saveSnapshot(res P2PScanResult) {
	if res.Snapshot == nil {
		return
	}
	s.saveDialog("Сохранить снимок", safeFileName(res.Serial)+".png", func(path string) {
		f, err := os.Create(path)
		if err != nil {
			s.setStatus(err.Error())
			return
		}
		err = png.Encode(f, res.Snapshot)
		closeErr := f.Close()
		if err != nil {
			s.setStatus("Ошибка PNG: " + err.Error())
		} else if closeErr != nil {
			s.setStatus(closeErr.Error())
		} else {
			s.setStatus("Снимок сохранён: " + path)
		}
	})
}

func (s *appState) importText() {
	err := s.app.FileDialog().OpenFile(windowID, ui.DialogOptions{Title: "Импортировать текст", Filters: []ui.FileFilter{{Name: "Text files", Extensions: []string{"txt"}}}}, func(files []ui.FileAccess, err error) {
		if err != nil {
			s.setStatus(err.Error())
			return
		}
		if len(files) == 0 {
			return
		}
		path, e := files[0].LocalPath()
		_ = files[0].Close()
		if e != nil {
			s.setStatus(e.Error())
			return
		}
		data, e := os.ReadFile(path)
		if e != nil {
			s.setStatus(e.Error())
			return
		}
		s.editorModel = ui.NewTextModel(string(data))
		s.setStatus("Текст импортирован")
		s.app.RequestUpdate()
	})
	if err != nil {
		s.setStatus(err.Error())
	}
}

func (s *appState) exportText() {
	s.saveDialog("Скачать текст", "TxtData.txt", func(path string) {
		// The model is read on the UI thread before the background write.
		var content string
		s.app.Sync(func() { content = s.editorModel.Text() })
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			s.setStatus("Ошибка сохранения: " + err.Error())
		} else {
			s.setStatus("Файл сохранён: " + path)
		}
	})
}

func (s *appState) setStatus(value string) {
	if s.app == nil {
		s.status = value
		return
	}
	s.app.Post(func() { s.status = value; s.app.RequestUpdate() })
}

func (s *appState) addLog(value string) {
	if s.app == nil {
		return
	}
	s.app.Post(func() {
		s.mu.Lock()
		if len(s.log) > 12000 {
			s.log = s.log[len(s.log)-9000:]
		}
		if s.log == "" {
			s.log = value
		} else {
			s.log += "\n" + value
		}
		text := s.log
		s.mu.Unlock()
		s.textModel = ui.NewTextModel(text)
		s.app.RequestUpdate()
	})
}

func displayPath(path string) string {
	if path == "" {
		return "не выбран"
	}
	return filepath.Base(path)
}
func yesNo(v bool) string {
	if v {
		return "Да"
	}
	return "Нет"
}
func ipButtonText(running bool) string {
	if running {
		return "Остановить сканирование"
	}
	return "Запуск сканирования"
}
func cloudButtonText(running bool) string {
	if running {
		return "Остановить скан"
	}
	return "Запустить скан"
}
func limitRunes(v string, n int) string {
	r := []rune(v)
	if len(r) > n {
		return string(r[:n])
	}
	return v
}
func safeFileName(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "snapshot"
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return '_'
		}
		return r
	}, v)
}

func getCameraType(serial string) string {
	serial = strings.ToUpper(strings.TrimSpace(serial))
	switch {
	case strings.Contains(serial, "PAZ"):
		return "Регистратор"
	case strings.Contains(serial, "PAJ"):
		return "Домофон"
	case strings.Contains(serial, "PAG"):
		return "Камера/ПВЗ"
	default:
		return "Камера?"
	}
}
