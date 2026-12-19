package main

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-gui/goui/theme/modern"
	"github.com/golang-gui/goui/ui"
)

// ---------------------------------------------------------------------------
// Shared app state (lives for the whole process; not recreated on rebuild)
// ---------------------------------------------------------------------------

type pageID string

const (
	pageMenu     pageID = "menu"
	pageScan     pageID = "scan"
	pageCrash    pageID = "crash"
	pageEditor   pageID = "editor"
	pageSettings pageID = "settings"
)

type appState struct {
	page ui.State[pageID]

	// IP-scan page
	threadsText   ui.State[string]
	portText      ui.State[string]
	filterText    ui.State[string]
	ruleFullSN    ui.State[bool] // true = keep full serial
	ipFileName    ui.State[string]
	ipFilePath    ui.State[string]
	ipStatus      ui.State[string]
	ipLog         ui.State[string]
	ipScanning    ui.State[bool]
	cancelIPScan  context.CancelFunc
	ipScanMu      sync.Mutex

	// Crash / cloud page
	workersText   ui.State[string]
	rpsText       ui.State[string]
	fixCam        ui.State[bool]
	snapCam       ui.State[bool]
	textCam       ui.State[bool]
	cloudFileName ui.State[string]
	cloudFilePath ui.State[string]
	crashStatus   ui.State[string]
	crashLog      ui.State[string]
	cloudScanning ui.State[bool]
	cancelCloud   context.CancelFunc
	cloudMu       sync.Mutex
	snapshots     ui.State[[]snapCard]
	snapTotal     ui.State[int]

	// Text editor
	editorText ui.State[string]

	// Settings / overlay text (persisted lightly via env or file if you want)
	channelText ui.State[string]
	customText  ui.State[string]
	gradOn      ui.State[bool]
}

type snapCard struct {
	Serial  string
	Details string
	Img     image.Image
}

func newState() *appState {
	s := &appState{
		page:          ui.MakeState(pageMenu),
		threadsText:   ui.MakeState("50"),
		portText:      ui.MakeState("37777"),
		filterText:    ui.MakeState("PAG, PAZ, PAJ"),
		ruleFullSN:    ui.MakeState(false),
		ipFileName:    ui.MakeState(""),
		ipFilePath:    ui.MakeState(""),
		ipStatus:      ui.MakeState("Настройки сканера"),
		ipLog:         ui.MakeState(""),
		ipScanning:    ui.MakeState(false),

		workersText:   ui.MakeState("200"),
		rpsText:       ui.MakeState("500"),
		fixCam:        ui.MakeState(true),
		snapCam:       ui.MakeState(true),
		textCam:       ui.MakeState(true),
		cloudFileName: ui.MakeState(""),
		cloudFilePath: ui.MakeState(""),
		crashStatus:   ui.MakeState("Ожидание ввода параметров..."),
		crashLog:      ui.MakeState(""),
		cloudScanning: ui.MakeState(false),
		snapshots:     ui.MakeState([]snapCard{}),
		snapTotal:     ui.MakeState(0),

		editorText: ui.MakeState(""),

		channelText: ui.MakeState("DahuCrush"),
		customText:  ui.MakeState("kitchen\nthis room good"),
		gradOn:      ui.MakeState(true),
	}
	return s
}

func appendLog(st ui.State[string], line string) {
	st.Update(func(cur string) string {
		if len(cur) > 4000 {
			cur = cur[len(cur)-3000:]
		}
		if cur == "" {
			return line
		}
		return cur + "\n" + line
	})
}

// ---------------------------------------------------------------------------
// Entry
// ---------------------------------------------------------------------------

func main() {
	st := newState()

	err := ui.Run("com.dahucrush.app", func(app ui.App) ui.RootView {
		return ui.Root().
			StyleSheet(modern.FromSettings(app.Settings())).
			Windows(
				ui.Window("main").
					Title("DahuCrush").
					Size(480, 620).
					Content(buildRoot(app, st)),
			)
	})
	if err != nil {
		log.Fatal(err)
	}
}

func buildRoot(app ui.App, st *appState) ui.View {
	return ui.Build(func() ui.View {
		switch st.page.Get() {
		case pageScan:
			return pageScanView(app, st)
		case pageCrash:
			return pageCrashView(app, st)
		case pageEditor:
			return pageEditorView(app, st)
		case pageSettings:
			return pageSettingsView(app, st)
		default:
			return pageMenuView(app, st)
		}
	})
}

// ---------------------------------------------------------------------------
// Menu
// ---------------------------------------------------------------------------

func pageMenuView(app ui.App, st *appState) ui.View {
	return ui.VBox(
		ui.HBox(
			ui.Label("DahuCrush").StyleName("title"),
			ui.Spacer(),
			ui.Button("⚙").OnClick(func() {
				st.page.Set(pageSettings)
			}),
		),
		ui.Spacer(),
		ui.Button("1. Круш камер").OnClick(func() {
			st.page.Set(pageCrash)
		}),
		ui.Button("2. Скан префиксов из айпи").OnClick(func() {
			st.page.Set(pageScan)
		}),
		ui.Button("3. Редактор текста").OnClick(func() {
			st.page.Set(pageEditor)
		}),
		ui.Spacer(),
	).Spacing(12).Padding(20)
}

// ---------------------------------------------------------------------------
// IP-prefix scan page
// ---------------------------------------------------------------------------

func pageScanView(app ui.App, st *appState) ui.View {
	startLabel := "Запуск Сканирования"
	if st.ipScanning.Get() {
		startLabel = "Остановить Сканирование"
	}

	return ui.VBox(
		ui.Label("Скан префиксов из айпи").StyleName("title"),
		ui.Label("Исходный файл: "+orDash(st.ipFileName.Get())),
		ui.Button("Выбрать файл с IP").OnClick(func() {
			_ = app.FileDialog().OpenFile("main", ui.DialogOptions{
				Filters: []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
			}, func(files []ui.FileAccess, err error) {
				if err != nil || len(files) == 0 {
					st.ipStatus.Set("Выбор файла отменен")
					return
				}
				f := files[0]
				path, _ := f.LocalPath()
				name := f.Name()
				_ = f.Close()
				st.ipFilePath.Set(path)
				st.ipFileName.Set(name)
				st.ipStatus.Set("Выбран файл: " + name)
				st.ipLog.Set("Файл целей успешно загружен.\n")
			})
		}),
		formRow("Потоки (Threads):", ui.TextInput().Text(st.threadsText.Get()).OnChange(func(t string) {
			st.threadsText.Set(t)
		})),
		formRow("Порт по умолчанию:", ui.TextInput().Text(st.portText.Get()).OnChange(func(t string) {
			st.portText.Set(t)
		})),
		formRow("Фильтр моделей:", ui.TextInput().Text(st.filterText.Get()).OnChange(func(t string) {
			st.filterText.Set(t)
		})),
		formRow("Полные серийники?:", toggleBtn(st.ruleFullSN)),
		ui.Button(startLabel).OnClick(func() {
			startOrStopIPScan(app, st)
		}),
		ui.Label(st.ipStatus.Get()),
		ui.TextView().
			Text(st.ipLog.Get()).
			ReadOnly(true).
			MinHeight(180),
		ui.Button("Назад в меню").OnClick(func() {
			st.page.Set(pageMenu)
		}),
	).Spacing(8).Padding(16)
}

func startOrStopIPScan(app ui.App, st *appState) {
	st.ipScanMu.Lock()
	defer st.ipScanMu.Unlock()

	if st.ipScanning.Get() {
		if st.cancelIPScan != nil {
			st.cancelIPScan()
		}
		st.ipStatus.Set("Остановка сканирования...")
		appendLog(st.ipLog, "Запрос на отмену отправлен.")
		return
	}

	path := st.ipFilePath.Get()
	if path == "" {
		st.ipStatus.Set("Сначала выберите файл с IP!")
		return
	}

	data, err := os.ReadFile(path)
	if err != nil {
		st.ipStatus.Set("Не удалось прочитать файл")
		appendLog(st.ipLog, err.Error())
		return
	}

	concurrency, _ := strconv.Atoi(strings.TrimSpace(st.threadsText.Get()))
	if concurrency < 1 {
		concurrency = 50
	}
	if concurrency > 1000 {
		concurrency = 1000
	}
	basePort, _ := strconv.Atoi(strings.TrimSpace(st.portText.Get()))
	if basePort <= 0 || basePort > 65535 {
		basePort = 37777
	}

	var allowed []string
	for _, p := range strings.Split(st.filterText.Get(), ",") {
		if c := strings.TrimSpace(p); c != "" {
			allowed = append(allowed, strings.ToUpper(c))
		}
	}

	clean := strings.ReplaceAll(string(data), "\r", "")
	lines := strings.Split(clean, "\n")
	var targets []string
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// SCANNER: replace with your ParseTarget
		parsed := parseTargetStub(line)
		if len(parsed) == 0 {
			appendLog(st.ipLog, fmt.Sprintf("Строка %d пропущена: %s", i+1, line))
			continue
		}
		for _, p := range parsed {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if _, _, err := net.SplitHostPort(p); err == nil {
				targets = append(targets, p)
			} else {
				targets = append(targets, net.JoinHostPort(p, strconv.Itoa(basePort)))
			}
		}
	}

	appendLog(st.ipLog, fmt.Sprintf("Найдено: %d", len(targets)))
	if len(targets) == 0 {
		st.ipStatus.Set("Валидные IP не найдены")
		return
	}

	_ = app.FileDialog().SaveFile("main", ui.DialogOptions{
		DefaultName: "prefixes.txt",
		Filters:     []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
	}, func(files []ui.FileAccess, err error) {
		if err != nil || len(files) == 0 {
			st.ipStatus.Set("Сохранение результатов отменено")
			return
		}
		out := files[0]
		outPath, _ := out.LocalPath()
		_ = out.Close()

		ctx, cancel := context.WithCancel(context.Background())
		st.cancelIPScan = cancel
		st.ipScanning.Set(true)
		st.ipStatus.Set(fmt.Sprintf("Сканирование %d целей...", len(targets)))
		appendLog(st.ipLog, "Выходной файл подтвержден.")

		go func() {
			defer func() {
				st.ipScanning.Set(false)
				st.cancelIPScan = nil
			}()

			f, err := os.Create(outPath)
			if err != nil {
				st.ipStatus.Set("Ошибка создания файла: " + err.Error())
				return
			}
			defer f.Close()

			var success uint64
			// SCANNER: replace with your Run(ctx, Options{...}, callback)
			_ = runScanStub(ctx, targets, basePort, concurrency, func(serial, model, target string) {
				if len(allowed) > 0 {
					ok := false
					su := strings.ToUpper(serial)
					for _, a := range allowed {
						if strings.Contains(su, a) {
							ok = true
							break
						}
					}
					if !ok {
						return
					}
				}
				final := serial
				if !st.ruleFullSN.Get() && len(final) > 10 {
					final = final[:10]
				}
				atomic.AddUint64(&success, 1)
				appendLog(st.ipLog, fmt.Sprintf("[FOUND] %s -> %s (%s)", target, final, model))
				_, _ = f.WriteString(final + "\n")
			}, func(checked, hit, total uint64) {
				pct := 0.0
				if total > 0 {
					pct = float64(checked) / float64(total) * 100
				}
				st.ipStatus.Set(fmt.Sprintf("Прогресс: %.2f%% (%d / %d) | Найдено: %d",
					pct, checked, total, hit))
			})

			if ctx.Err() == context.Canceled {
				st.ipStatus.Set("Сканирование остановлено")
				appendLog(st.ipLog, "Сканирование принудительно прервано.")
			} else {
				n := atomic.LoadUint64(&success)
				st.ipStatus.Set(fmt.Sprintf("Найдено устройств: %d", n))
				appendLog(st.ipLog, fmt.Sprintf("Сканирование полностью завершено. Найдено: %d", n))
			}
		}()
	})
}

// ---------------------------------------------------------------------------
// Crash / P2P page
// ---------------------------------------------------------------------------

func pageCrashView(app ui.App, st *appState) ui.View {
	startLabel := "Запустить Скан"
	if st.cloudScanning.Get() {
		startLabel = "Остановить Скан"
	}

	cards := make([]ui.View, 0)
	for _, c := range st.snapshots.Get() {
		card := c
		cards = append(cards, ui.VBox(
			ui.Label(getCameraType(card.Serial)),
			ui.Label("SN: "+card.Serial),
			ui.Label("Инфо: "+card.Details),
			ui.HBox(
				ui.Button("Копировать SN").OnClick(func() {
					_ = app.Clipboard().SetText(card.Serial)
					appendLog(st.crashLog, "SN скопирован: "+card.Serial)
				}),
				ui.Button("Сохранить снап").OnClick(func() {
					if card.Img == nil {
						return
					}
					_ = app.FileDialog().SaveFile("main", ui.DialogOptions{
						DefaultName: card.Serial + ".png",
						Filters:     []ui.FileFilter{{Name: "PNG", Patterns: []string{"*.png"}}},
					}, func(files []ui.FileAccess, err error) {
						if err != nil || len(files) == 0 {
							return
						}
						path, _ := files[0].LocalPath()
						_ = files[0].Close()
						f, e := os.Create(path)
						if e != nil {
							return
						}
						_ = png.Encode(f, card.Img)
						_ = f.Close()
						appendLog(st.crashLog, "Фото сохранено: "+card.Serial)
					})
				}),
			),
		).Padding(8))
	}

	return ui.VBox(
		ui.Label("Круш камер").StyleName("title"),
		formRow("Воркеры (Сокеты):", ui.TextInput().Text(st.workersText.Get()).OnChange(func(t string) {
			st.workersText.Set(t)
		})),
		formRow("Лимит RPS:", ui.TextInput().Text(st.rpsText.Get()).OnChange(func(t string) {
			st.rpsText.Set(t)
		})),
		formRow("Фикс каму?:", toggleBtn(st.fixCam)),
		formRow("Снапы?:", toggleBtn(st.snapCam)),
		formRow("Кастомний текст?:", toggleBtn(st.textCam)),
		ui.Label("Файл: "+orDash(st.cloudFileName.Get())),
		ui.Button("Выбрать файл").OnClick(func() {
			_ = app.FileDialog().OpenFile("main", ui.DialogOptions{
				Filters: []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
			}, func(files []ui.FileAccess, err error) {
				if err != nil || len(files) == 0 {
					st.crashStatus.Set("Выбор файла отменен")
					return
				}
				path, _ := files[0].LocalPath()
				name := files[0].Name()
				_ = files[0].Close()
				st.cloudFilePath.Set(path)
				st.cloudFileName.Set(name)
				st.crashStatus.Set("Выбран файл: " + name)
			})
		}),
		ui.Button(startLabel).OnClick(func() {
			startOrStopCloudScan(app, st)
		}),
		ui.Label(st.crashStatus.Get()),
		ui.TextView().Text(st.crashLog.Get()).ReadOnly(true).MinHeight(120),
		ui.Label(fmt.Sprintf("Снапов: %d", st.snapTotal.Get())),
		ui.Button("Очистить снапы").OnClick(func() {
			st.snapshots.Set(nil)
			st.snapTotal.Set(0)
		}),
		ui.ScrollView(
			ui.VBox(cards...).Spacing(6),
		).MinHeight(200),
		ui.Button("Назад в меню").OnClick(func() {
			st.page.Set(pageMenu)
		}),
	).Spacing(8).Padding(16)
}

func startOrStopCloudScan(app ui.App, st *appState) {
	st.cloudMu.Lock()
	defer st.cloudMu.Unlock()

	if st.cloudScanning.Get() {
		if st.cancelCloud != nil {
			st.cancelCloud()
		}
		st.crashStatus.Set("Остановка сканирования")
		appendLog(st.crashLog, "Запрос на отмену отправлен.")
		return
	}

	path := st.cloudFilePath.Get()
	if path == "" {
		st.crashStatus.Set("Сначала выберите исходный файл!")
		return
	}

	data, err := os.ReadFile(path)
	if err != nil {
		st.crashStatus.Set("Не удалось прочитать исходный файл: " + err.Error())
		return
	}

	workers, _ := strconv.Atoi(strings.TrimSpace(st.workersText.Get()))
	if workers < 1 {
		workers = 50
	}
	rps, _ := strconv.Atoi(strings.TrimSpace(st.rpsText.Get()))
	if rps < 1 {
		rps = 100
	}

	clean := strings.ReplaceAll(string(data), "\r", "")
	lines := strings.Split(clean, "\n")
	var sample string
	var total int
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			total++
			if sample == "" {
				sample = line
			}
		}
	}
	if total == 0 {
		st.crashStatus.Set("Выбранный файл пуст!")
		return
	}

	isSerials := len(sample) >= 13
	defaultName := "serials.txt"
	if isSerials {
		defaultName = "crushed.txt"
	}

	_ = app.FileDialog().SaveFile("main", ui.DialogOptions{
		DefaultName: defaultName,
		Filters:     []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
	}, func(files []ui.FileAccess, err error) {
		if err != nil || len(files) == 0 {
			st.crashStatus.Set("Сохранение отменено")
			return
		}
		outPath, _ := files[0].LocalPath()
		_ = files[0].Close()

		ctx, cancel := context.WithCancel(context.Background())
		st.cancelCloud = cancel
		st.cloudScanning.Set(true)

		go func() {
			defer func() {
				st.cloudScanning.Set(false)
				st.cancelCloud = nil
			}()

			out, err := os.Create(outPath)
			if err != nil {
				st.crashStatus.Set("Ошибка: " + err.Error())
				return
			}
			defer out.Close()

			if isSerials {
				st.crashStatus.Set("Крушим камеры")
				st.crashLog.Set("Файл имеет серийники\n")
				// SCANNER: StartP2PModuleScan(ctx, reader, workers, timeout, ch, getSnapshots, isFix, isText, cameraConfig)
				ch := make(chan p2pResult, 100)
				go func() {
					_ = startP2PStub(ctx, strings.NewReader(clean), workers, 6*time.Second, ch,
						st.snapCam.Get(), st.fixCam.Get(), st.textCam.Get(),
						st.channelText.Get(), strings.Split(st.customText.Get(), "\n"))
					close(ch)
				}()
				var idx int64
				vuln := 0
				for res := range ch {
					n := atomic.AddInt64(&idx, 1)
					if res.Snapshot != nil {
						st.snapshots.Update(func(cur []snapCard) []snapCard {
							return append(cur, snapCard{Serial: res.Serial, Details: res.Details, Img: res.Snapshot})
						})
						st.snapTotal.Update(func(v int) int { return v + 1 })
					}
					if res.Vulnerable {
						vuln++
						appendLog(st.crashLog, fmt.Sprintf("[%s] Serial: %s | %s", res.Status, res.Serial, res.Details))
						_, _ = out.WriteString(fmt.Sprintf("%s;%s;%s\n", res.Serial, res.Status, res.Details))
					}
					if n%10 == 0 || int(n) == total {
						pct := float64(n) / float64(total) * 100
						st.crashStatus.Set(fmt.Sprintf("Прогресс: %.2f%% (%d / %d) | Найдено: %d",
							pct, n, total, vuln))
					}
				}
				if ctx.Err() == context.Canceled {
					st.crashStatus.Set("Остановлено пользователем")
				} else {
					st.crashStatus.Set("P2P Скан завершен!")
					appendLog(st.crashLog, fmt.Sprintf("Проверка окончена. Сохранено: %d.", vuln))
				}
			} else {
				if len(sample) != 10 {
					st.crashStatus.Set("Для скана префикса должен быть 10 символов!")
					return
				}
				st.crashStatus.Set("Сканирование запущено...")
				st.crashLog.Set("Выходной файл создан\n")
				// SCANNER: ScanCloudPrefix(ctx, sample, workers, rps, onHit, onProgress)
				sent, hits, err := scanCloudStub(ctx, sample, workers, rps, func(serial string) {
					appendLog(st.crashLog, "Найдена камера: "+serial)
					_, _ = out.WriteString(serial + "\n")
				}, func(checked, success, total uint64) {
					pct := 0.0
					if total > 0 {
						pct = float64(checked) / float64(total) * 100
					}
					st.crashStatus.Set(fmt.Sprintf("Прогресс: %.2f%% (%d / %d) | Найдено: %d",
						pct, checked, total, success))
				})
				if ctx.Err() == context.Canceled {
					st.crashStatus.Set("Сканирование прервано")
				} else if err != nil {
					st.crashStatus.Set("Ошибка запуска сканера!")
					appendLog(st.crashLog, err.Error())
				} else {
					st.crashStatus.Set("Готово!")
					appendLog(st.crashLog, fmt.Sprintf("Проверено: %d, Живых: %d", sent, hits))
				}
			}
		}()
	})
}

// ---------------------------------------------------------------------------
// Text editor
// ---------------------------------------------------------------------------

func pageEditorView(app ui.App, st *appState) ui.View {
	return ui.VBox(
		ui.TextView().
			Text(st.editorText.Get()).
			OnChange(func(t string) { st.editorText.Set(t) }).
			MinHeight(360),
		ui.HBox(
			ui.Button("Назад в меню").OnClick(func() { st.page.Set(pageMenu) }),
			ui.Button("Импортировать файл").OnClick(func() {
				_ = app.FileDialog().OpenFile("main", ui.DialogOptions{
					Filters: []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
				}, func(files []ui.FileAccess, err error) {
					if err != nil || len(files) == 0 {
						return
					}
					path, _ := files[0].LocalPath()
					_ = files[0].Close()
					b, e := os.ReadFile(path)
					if e != nil {
						return
					}
					st.editorText.Set(string(b))
				})
			}),
			ui.Button("Скачать файл").OnClick(func() {
				_ = app.FileDialog().SaveFile("main", ui.DialogOptions{
					DefaultName: "TxtData.txt",
					Filters:     []ui.FileFilter{{Name: "Text", Patterns: []string{"*.txt"}}},
				}, func(files []ui.FileAccess, err error) {
					if err != nil || len(files) == 0 {
						return
					}
					path, _ := files[0].LocalPath()
					_ = files[0].Close()
					_ = os.WriteFile(path, []byte(st.editorText.Get()), 0o644)
				})
			}),
		).Spacing(8),
	).Spacing(8).Padding(16)
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

func pageSettingsView(app ui.App, st *appState) ui.View {
	return ui.VBox(
		ui.Label("Settings").StyleName("title"),
		formRow("Градиент:", toggleBtn(st.gradOn)),
		ui.Label("Имя канала (макс 32)"),
		ui.TextInput().Text(st.channelText.Get()).OnChange(func(t string) {
			st.channelText.Set(t)
		}),
		ui.Label("Кастомний текст (макс 5×22)"),
		ui.TextView().Text(st.customText.Get()).OnChange(func(t string) {
			st.customText.Set(t)
		}).MinHeight(100),
		ui.Button("Сохранить Текст").OnClick(func() {
			ch := []rune(strings.TrimSpace(st.channelText.Get()))
			if len(ch) > 32 {
				ch = ch[:32]
			}
			st.channelText.Set(string(ch))
			lines := strings.Split(strings.ReplaceAll(st.customText.Get(), "\r", ""), "\n")
			if len(lines) > 5 {
				lines = lines[:5]
			}
			for i, l := range lines {
				r := []rune(strings.TrimSpace(l))
				if len(r) > 22 {
					r = r[:22]
				}
				lines[i] = string(r)
			}
			st.customText.Set(strings.Join(lines, "\n"))
		}),
		ui.Button("Назад").OnClick(func() { st.page.Set(pageMenu) }),
	).Spacing(10).Padding(16)
}

// ---------------------------------------------------------------------------
// Small helpers
// ---------------------------------------------------------------------------

func formRow(label string, child ui.View) ui.View {
	return ui.HBox(
		ui.Label(label).MinWidth(140),
		child,
	).Spacing(8)
}

func toggleBtn(s ui.State[bool]) ui.View {
	label := "Нет"
	if s.Get() {
		label = "Да"
	}
	return ui.Button(label).OnClick(func() {
		s.Update(func(v bool) bool { return !v })
	})
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func getCameraType(serial string) string {
	s := strings.ToUpper(strings.TrimSpace(serial))
	switch {
	case strings.Contains(s, "PAZ"):
		return "Регистратор"
	case strings.Contains(s, "PAJ"):
		return "Домофон"
	case strings.Contains(s, "PAG"):
		return "Камера/ПВЗ"
	default:
		return "Камера?"
	}
}

// ---------------------------------------------------------------------------
// Stubs — replace with your real scanner package
// ---------------------------------------------------------------------------

func parseTargetStub(line string) []string {
	// SCANNER: return ParseTarget(line)
	return []string{line}
}

func runScanStub(
	ctx context.Context,
	targets []string,
	port, concurrency int,
	onHit func(serial, model, target string),
	onProg func(checked, hit, total uint64),
) error {
	// SCANNER: return Run(ctx, Options{Targets: targets, Port: port, ...}, ...)
	total := uint64(len(targets))
	for i, t := range targets {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		onProg(uint64(i+1), 0, total)
		_ = t
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

type p2pResult struct {
	Serial     string
	Status     string
	Details    string
	Vulnerable bool
	Snapshot   image.Image
}

func startP2PStub(
	ctx context.Context,
	r io.Reader,
	workers int,
	timeout time.Duration,
	out chan<- p2pResult,
	getSnap, fix, text bool,
	channel string,
	lines []string,
) error {
	// SCANNER: return StartP2PModuleScan(...)
	_ = r
	_ = workers
	_ = timeout
	_ = getSnap
	_ = fix
	_ = text
	_ = channel
	_ = lines
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(50 * time.Millisecond):
		return nil
	}
}

func scanCloudStub(
	ctx context.Context,
	prefix string,
	workers, rps int,
	onHit func(string),
	onProg func(checked, success, total uint64),
) (sent, hits uint64, err error) {
	// SCANNER: return ScanCloudPrefix(...)
	_ = prefix
	_ = workers
	_ = rps
	for i := uint64(0); i < 20; i++ {
		select {
		case <-ctx.Done():
			return i, hits, ctx.Err()
		default:
		}
		onProg(i+1, hits, 20)
		time.Sleep(10 * time.Millisecond)
	}
	return 20, hits, nil
}