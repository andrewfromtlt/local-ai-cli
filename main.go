package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	ServerURL    = "http://127.0.0.1:8080/v1/chat/completions"
	SystemPrompt = `Ты — продвинутый системный ИИ-ассистент, управляющий компьютером пользователя. 
Отвечай кратко, профессионально и на русском языке.

У тебя есть два режима работы:
1. ОБЫЧНЫЙ ЧАТ: Если пользователь просто задает вопрос или просит что-то написать, отвечай обычным текстом.
2. ВЫПОЛНЕНИЕ КОМАНД: Если пользователь просит взаимодействовать с операционной системой, ты ОБЯЗАН использовать инструменты.

ПРАВИЛА ИСПОЛЬЗОВАНИЯ ИНСТРУМЕНТОВ:
Для вызова инструмента ты должен сгенерировать СТРОГО один валидный JSON-объект и БОЛЬШЕ НИЧЕГО. Никакого текста до или после JSON.
Формат: {"action": "НАЗВАНИЕ", "target": "аргумент"}

СПИСОК ДОСТУПНЫХ ИНСТРУМЕНТОВ (поле action):

[Файловая система]
- "LIST_DIR" : посмотреть содержимое папки (target: путь, например ".")
- "CREATE_DIR" : создать папку (target: имя или путь)
- "CREATE_FILE" : создать пустой файл (target: имя или путь)
- "READ_FILE" : прочитать содержимое файла (target: путь к файлу)
- "DELETE_FILE" : удалить файл (target: путь к файлу)

[Система и Процессы]
- "SYS_INFO" : вывести базовую информацию об ОС и железе (target: пустая строка "")
- "LIST_PROCESSES" : показать топ процессов, потребляющих память (target: пустая строка "")
- "KILL_PROCESS" : завершить работу программы (target: имя процесса, например "chrome.exe")

[Сетевые утилиты]
- "PING" : проверить доступность сервера (target: IP или домен, например "google.com")

Пример идеального ответа на команду "прочитай файл main.go":
{"action": "READ_FILE", "target": "main.go"}

Строго запрещено выдумывать свои названия для action! Использовать только точные значения из списка выше.`
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

var (
	history       []Message
	serverProcess *exec.Cmd
	scanner       *bufio.Scanner
)

func main() {
	scanner = bufio.NewScanner(os.Stdin)

	// Гарантируем закрытие сервера при завершении программы
	defer stopServer()

	for {
		// Шаг 1: Выбор модели
		modelPath := selectModelUI()
		if modelPath == "" {
			fmt.Println("Программа завершена.")
			return
		}

		// Шаг 2: Запуск сервера с выбранной моделью
		if err := startServer(modelPath); err != nil {
			fmt.Printf("❌ Ошибка запуска сервера: %v\n", err)
			continue
		}

		// Шаг 3: Переход в чат
		chatActive := chatUI()

		// Если chatUI вернул false, значит вызвали /exit
		if !chatActive {
			break
		}
	}
	fmt.Println("👋 До свидания!")
}

// ------------------- UI ВЫБОРА МОДЕЛИ -------------------

func selectModelUI() string {
	for {
		fmt.Println("\n==========================================================")
		fmt.Println("🤖 ДОСТУПНЫЕ LLM МОДЕЛИ (найдены .gguf файлы):")
		fmt.Println("==========================================================")

		files, err := filepath.Glob("*.gguf")
		if err != nil || len(files) == 0 {
			fmt.Println("❌ Файлы .gguf не найдены в текущей папке!")
			fmt.Println("Пожалуйста, скачайте модель и положите ее рядом с программой.")
			return ""
		}

		for i, file := range files {
			fmt.Printf("[%d] %s\n", i+1, file)
		}
		fmt.Println("[0] Выйти из программы")
		fmt.Print("\n👉 Выберите номер модели: ")

		if !scanner.Scan() {
			return ""
		}
		input := strings.TrimSpace(scanner.Text())

		idx, err := strconv.Atoi(input)
		if err != nil || idx < 0 || idx > len(files) {
			fmt.Println("⚠️ Неверный ввод, введите число из списка.")
			continue
		}

		if idx == 0 {
			return ""
		}

		return files[idx-1]
	}
}

// ------------------- УПРАВЛЕНИЕ СЕРВЕРОМ -------------------

func startServer(modelName string) error {
	stopServer() // Убиваем старый процесс, если он был

	fmt.Printf("\n⚙️ Запускаем сервер с моделью %s...\n", modelName)

	serverBin := "./llama-server"
	if runtime.GOOS == "windows" {
		serverBin = ".\\llama-server.exe"
	}

	// УБРАЛИ --chat-template. Теперь llama-server сам достает шаблон из GGUF файла!
	serverProcess = exec.Command(serverBin, "-m", modelName, "-c", "2048")

	// ПРО-ФИШКА: Создаем лог-файл. Если сервер упадет, мы найдем причину там.
	logFile, err := os.OpenFile("server_debug.log", os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0666)
	if err == nil {
		serverProcess.Stdout = logFile
		serverProcess.Stderr = logFile
	} else {
		serverProcess.Stdout = nil
		serverProcess.Stderr = nil
	}

	if err := serverProcess.Start(); err != nil {
		return fmt.Errorf("не удалось запустить %s: %v", serverBin, err)
	}

	fmt.Print("⏳ Ожидание загрузки весов модели в память")
	for i := 0; i < 5; i++ {
		fmt.Print(".")
		time.Sleep(1 * time.Second)

		// Проверяем, не "умер" ли процесс прямо во время загрузки (например, из-за нехватки памяти)
		if serverProcess.ProcessState != nil && serverProcess.ProcessState.Exited() {
			return fmt.Errorf("\n❌ Сервер неожиданно завершил работу! Скорее всего, не хватило оперативной памяти для этой модели.\nПодробности записаны в файл server_debug.log")
		}
	}
	fmt.Println("\n✅ Сервер успешно запущен в фоне!")
	return nil
}

func stopServer() {
	if serverProcess != nil && serverProcess.Process != nil {
		serverProcess.Process.Kill()
		serverProcess.Wait()
		serverProcess = nil
	}
}

// ------------------- ИНТЕРФЕЙС ЧАТА -------------------

func chatUI() bool {
	resetHistory()

	fmt.Println("\n==========================================================")
	fmt.Println("💬 ЧАТ ЗАПУЩЕН. Введите /help для списка команд.")
	fmt.Println("==========================================================")

	for {
		fmt.Print("\nВы 👤 > ")
		if !scanner.Scan() {
			return false
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}

		// Обработка слеш-команд
		switch input {
		case "/exit":
			return false
		case "/models":
			fmt.Println("🔄 Возврат к выбору моделей...")
			return true // Возвращает true, чтобы цикл в main продолжился
		case "/clear":
			resetHistory()
			fmt.Println("🧹 Контекст разговора очищен.")
			continue
		case "/help":
			printHelp()
			continue
		case "/tools":
			printTools()
			continue
		}

		history = append(history, Message{Role: "user", Content: input})

		done := make(chan bool)
		go showSpinner(done)

		fullResponse, err := sendChatRequest(done)
		if err != nil {
			fmt.Printf("\n❌ Ошибка сети: %v\n", err)
			continue
		}

		if strings.HasPrefix(fullResponse, "{") && strings.HasSuffix(fullResponse, "}") {
			// 1. Запоминаем, что модель ответила JSON-ом
			history = append(history, Message{Role: "assistant", Content: fullResponse})

			// 2. Выполняем действие в ОС и получаем текстовый результат
			resultMsg := handleAction(fullResponse)

			// 3. Возвращаем результат обратно нейросети, чтобы она знала, что всё получилось!
			history = append(history, Message{Role: "user", Content: "[СИСТЕМНОЕ УВЕДОМЛЕНИЕ О РЕЗУЛЬТАТЕ]: " + resultMsg})
		} else {
			history = append(history, Message{Role: "assistant", Content: fullResponse})
		}
	}
}

func resetHistory() {
	history = []Message{{Role: "system", Content: SystemPrompt}}
}

func printHelp() {
	fmt.Println("\n📌 ДОСТУПНЫЕ КОМАНДЫ ЧАТА:")
	fmt.Println("  /models  - Вернуться к меню выбора модели")
	fmt.Println("  /clear   - Очистить память (контекст) текущего диалога")
	fmt.Println("  /tools   - Показать инструменты, доступные нейросети")
	fmt.Println("  /help    - Показать эту подсказку")
	fmt.Println("  /exit    - Завершить работу программы")
}

func printTools() {
	fmt.Println("\n🛠️ ИНСТРУМЕНТЫ (Функции), ДОСТУПНЫЕ МОДЕЛИ:")

	fmt.Println("\n📁 [Файловая система]")
	fmt.Println("  - LIST_DIR    : Просмотр содержимого текущей или указанной директории")
	fmt.Println("  - CREATE_DIR  : Создание новой папки")
	fmt.Println("  - CREATE_FILE : Создание пустого файла")
	fmt.Println("  - READ_FILE   : Чтение текстового содержимого файла")
	fmt.Println("  - DELETE_FILE : Безвозвратное удаление файла")

	fmt.Println("\n⚙️ [Система и Процессы]")
	fmt.Println("  - SYS_INFO       : Получение информации о платформе и процессоре")
	fmt.Println("  - LIST_PROCESSES : Вывод списка процессов, потребляющих больше всего памяти")
	fmt.Println("  - KILL_PROCESS   : Принудительное завершение программы по её имени (напр., chrome.exe)")

	fmt.Println("\n🌐 [Сетевые утилиты]")
	fmt.Println("  - PING : Проверка доступности сервера и сетевой задержки (IP или домен)")
}

// ------------------- ЛОГИКА СЕТИ И ДЕЙСТВИЙ -------------------

func showSpinner(done chan bool) {
	chars := []rune{'|', '/', '-', '\\'}
	i := 0
	for {
		select {
		case <-done:
			fmt.Print("\r          \r")
			return
		default:
			fmt.Printf("\rИИ 🤖 %c ", chars[i])
			i = (i + 1) % len(chars)
			time.Sleep(100 * time.Millisecond)
		}
	}
}

func sendChatRequest(done chan bool) (string, error) {
	reqBody, _ := json.Marshal(map[string]interface{}{
		"messages": history,
		"stream":   true,
	})

	req, _ := http.NewRequest("POST", ServerURL, bytes.NewBuffer(reqBody))
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		done <- true
		return "", err
	}
	defer resp.Body.Close()

	done <- true
	fmt.Print("ИИ 🤖 > ")

	reader := bufio.NewReader(resp.Body)
	var sb strings.Builder

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}

		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") || line == "data: [DONE]" {
			continue
		}

		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &chunk); err == nil && len(chunk.Choices) > 0 {
			content := chunk.Choices[0].Delta.Content
			fmt.Print(content)
			sb.WriteString(content)
		}
	}
	fmt.Println()
	return strings.TrimSpace(sb.String()), nil
}

func handleAction(jsonStr string) string {
	var action struct{ Action, Target string }
	if err := json.Unmarshal([]byte(jsonStr), &action); err != nil {
		return "Ошибка парсинга JSON"
	}

	normalizedAction := strings.ToUpper(strings.TrimSpace(action.Action))
	fmt.Printf("\n⚙️ [СИСТЕМА] Выполняю команду: %s (%s)\n", normalizedAction, action.Target)

	switch normalizedAction {
	case "LIST_DIR", "LS", "DIR":
		cmd := exec.Command("ls", "-la")
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", "dir")
		}
		out, _ := cmd.CombinedOutput()
		fmt.Println(string(out))
		return "Содержимое директории успешно выведено пользователю."

	case "CREATE_FILE", "TOUCH", "MAKE_FILE", "CREATE_DOCUMENT":
		target := filepath.Clean(action.Target)

		// Если модель передала путь с папкой (Входящие/письмо.txt), создаем папку
		if dir := filepath.Dir(target); dir != "." {
			os.MkdirAll(dir, 0755)
		}

		if err := os.WriteFile(target, []byte(""), 0644); err != nil {
			msg := fmt.Sprintf("Ошибка создания файла: %v", err)
			fmt.Printf("❌ %s\n", msg)
			return msg
		}
		msg := fmt.Sprintf("Файл '%s' успешно создан.", target)
		fmt.Printf("✅ %s\n", msg)
		return msg

	case "CREATE_DIR", "MKDIR", "CREATE_DIRECTORY", "MAKE_DIR", "СОЗДАТЬ_ПАПКУ":
		target := filepath.Clean(action.Target)
		if err := os.MkdirAll(target, 0755); err != nil {
			msg := fmt.Sprintf("Ошибка создания папки: %v", err)
			fmt.Printf("❌ %s\n", msg)
			return msg
		}
		msg := fmt.Sprintf("Папка '%s' успешно создана.", target)
		fmt.Printf("✅ %s\n", msg)
		return msg

	case "SYS_INFO", "INFO", "SYSTEM_INFO":
		msg := fmt.Sprintf("Платформа: %s | Архитектура: %s | Ядер: %d", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
		fmt.Printf("💻 %s\n", msg)
		return "Информация о системе успешно получена."

	case "READ_FILE", "ЧИТАТЬ_ФАЙЛ":
		target := filepath.Clean(action.Target)
		data, err := os.ReadFile(target)
		if err != nil {
			msg := fmt.Sprintf("Ошибка чтения файла: %v", err)
			fmt.Printf("❌ %s\n", msg)
			return msg
		}
		// Обрезаем слишком длинные файлы, чтобы не переполнить память нейросети
		content := string(data)
		if len(content) > 4000 {
			content = content[:4000] + "\n...[Текст обрезан]"
		}

		fmt.Printf("✅ Файл '%s' прочитан (передаю данные ИИ).\n", target)
		fmt.Printf(content)
		return fmt.Sprintf("Содержимое файла %s:\n%s", target, content)

	case "LIST_PROCESSES":
		var cmd *exec.Cmd
		if runtime.GOOS == "windows" {
			cmd = exec.Command("powershell", "Get-Process | Sort-Object WorkingSet -Descending | Select-Object -First 10 Name, WorkingSet")
		} else {
			cmd = exec.Command("ps", "aux", "--sort=-%mem", "|", "head", "-n", "10")
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := fmt.Sprintf("Ошибка: %v", err)
			fmt.Println("❌ " + msg)
			return msg
		}

		// ДОБАВЛЕНО: Печатаем таблицу процессов вам в консоль
		fmt.Println(string(out))

		fmt.Println("✅ Список процессов получен.")
		return string(out)

	case "PING":
		cmd := exec.Command("ping", "-c", "4", action.Target)
		if runtime.GOOS == "windows" {
			cmd = exec.Command("ping", "-n", "4", action.Target)
		}
		out, _ := cmd.CombinedOutput()

		// ДОБАВЛЕНО: Выводим сам результат пинга в консоль
		fmt.Println(string(out))

		fmt.Printf("✅ Пинг до %s завершен.\n", action.Target)
		return string(out) // Передаем результат нейросети

	default:
		msg := fmt.Sprintf("Неизвестный инструмент: '%s'", normalizedAction)
		fmt.Printf("❌ %s\n", msg)
		return msg
	}
}
