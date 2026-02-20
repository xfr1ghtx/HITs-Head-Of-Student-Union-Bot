package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

const (
	defaultRPCURL = "https://studprofcom.tsu.ru/api/v1/jsonrpc"
	dateLayout    = "2006-01-02"

	commandWeekText       = "события на ближайшую неделю"
	commandMonthText      = "события на ближайший месяц"
	commandComplimentText = "комплимент профбюро"
	commandQuestionText   = "вопрос-да/нет"
	commandAboutText      = "обо мне"
	commandTeamStatusText = "team status"

	showDirectAnswerCallbackPrefix = "show_direct_answer:"
	showQuizHintCallbackPrefix     = "show_quiz_hint:"
)

var compliments = generateCompliments()
var quizQuestions = parseQuizQuestions()
var directQuestions = parseDirectQuestions()
var historyDatePattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

type rpcRequest struct {
	JSONRPC string         `json:"jsonrpc"`
	Method  string         `json:"method"`
	Params  rpcRequestBody `json:"params"`
}

type rpcRequestBody struct {
	DateFrom string `json:"dateFrom"`
	DateTo   string `json:"dateTo"`
}

type rpcResponse struct {
	Result []event `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type usersListRequest struct {
	JSONRPC string                `json:"jsonrpc"`
	Method  string                `json:"method"`
	Params  usersListRequestParam `json:"params"`
}

type usersListRequestParam struct {
	Filters usersListFilters `json:"filters"`
	Page    int              `json:"page"`
}

type usersListFilters struct {
	Comission string `json:"comission"`
}

type usersListResponse struct {
	Result usersListResult `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type usersListResult struct {
	CurrentPage int        `json:"current_page"`
	LastPage    int        `json:"last_page"`
	Users       []teamUser `json:"users"`
}

type teamUser struct {
	Name                       string `json:"name"`
	HistoryUpdatingUnionTicket string `json:"history_updating_union_ticket"`
}

type teamStatusItem struct {
	Name             string
	LatestHistoryRaw string
	LatestHistory    time.Time
	IsExpired        bool
}

type event struct {
	ID       int    `json:"id"`
	Title    string `json:"title"`
	DateFrom string `json:"date_from"`
	DateTill string `json:"date_till"`
}

type quizQuestion struct {
	Text   string
	Hint   string
	Answer bool
}

type directQuestion struct {
	Text   string
	Answer string
}

func main() {
	token := strings.TrimSpace(os.Getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		log.Fatal("TELEGRAM_BOT_TOKEN is required")
	}

	rpcURL := strings.TrimSpace(os.Getenv("EVENTS_RPC_URL"))
	if rpcURL == "" {
		rpcURL = defaultRPCURL
	}
	usersListToken := strings.TrimSpace(os.Getenv("USERS_LIST_BEARER_TOKEN"))
	usersListComission := strings.TrimSpace(os.Getenv("USERS_LIST_COMISSION"))
	if usersListComission == "" {
		usersListComission = "profbyuro-vysshej-it-shkoly"
	}

	bot, err := tgbotapi.NewBotAPI(token)
	if err != nil {
		log.Fatalf("failed to initialize telegram bot: %v", err)
	}

	_, err = bot.Request(tgbotapi.NewSetMyCommands(
		tgbotapi.BotCommand{Command: "week", Description: "События на ближайшую неделю"},
		tgbotapi.BotCommand{Command: "month", Description: "События на ближайший месяц"},
		tgbotapi.BotCommand{Command: "compliment", Description: "Случайный комплимент для Профбюро ВИТШ"},
		tgbotapi.BotCommand{Command: "question", Description: "Случайный вопрос (квиз или открытый)"},
		tgbotapi.BotCommand{Command: "about", Description: "Обо мне"},
		tgbotapi.BotCommand{Command: "team_status", Description: "Статус профбюро по профбилетам"},
	))
	if err != nil {
		log.Printf("failed to set bot commands: %v", err)
	}

	log.Printf("bot authorized as @%s", bot.Self.UserName)

	updateConfig := tgbotapi.NewUpdate(0)
	updateConfig.Timeout = 60
	updates := bot.GetUpdatesChan(updateConfig)

	for update := range updates {
		if update.CallbackQuery != nil {
			handleCallbackQuery(bot, update.CallbackQuery)
			continue
		}

		if update.Message == nil {
			continue
		}

		action := detectAction(update.Message)
		switch action {
		case "help":
			msg := tgbotapi.NewMessage(update.Message.Chat.ID, helpText())
			msg.ParseMode = tgbotapi.ModeMarkdownV2
			attachReplyContext(update.Message, &msg)
			msg.ReplyMarkup = commandKeyboard()
			if _, err := bot.Send(msg); err != nil {
				log.Printf("failed to send help message: %v", err)
			}
		case "week":
			sendEvents(bot, update.Message, rpcURL, 7)
		case "month":
			sendEvents(bot, update.Message, rpcURL, 30)
		case "compliment":
			sendCompliment(bot, update.Message)
		case "question":
			sendQuestionQuiz(bot, update.Message)
		case "about":
			sendAbout(bot, update.Message)
		case "team_status":
			sendTeamStatus(bot, update.Message, rpcURL, usersListToken, usersListComission)
		default:
			// Ignore unrelated messages to avoid chat spam.
			continue
		}
	}
}

func detectAction(message *tgbotapi.Message) string {
	if message == nil {
		return ""
	}

	if message.IsCommand() {
		switch strings.ToLower(strings.TrimSpace(message.Command())) {
		case "start", "help":
			return "help"
		case "week":
			return "week"
		case "month":
			return "month"
		case "compliment":
			return "compliment"
		case "question":
			return "question"
		case "about":
			return "about"
		case "team_status":
			return "team_status"
		default:
			return ""
		}
	}

	text := strings.TrimSpace(strings.ToLower(message.Text))
	switch text {
	case commandWeekText:
		return "week"
	case commandMonthText:
		return "month"
	case commandComplimentText:
		return "compliment"
	case commandQuestionText:
		return "question"
	case commandAboutText:
		return "about"
	case commandTeamStatusText:
		return "team_status"
	default:
		return ""
	}
}

func sendEvents(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message, rpcURL string, days int) {
	if sourceMessage == nil {
		return
	}

	chatID := sourceMessage.Chat.ID
	now := time.Now()
	dateFrom := now.Format(dateLayout)
	dateTo := now.AddDate(0, 0, days).Format(dateLayout)

	events, err := getEvents(rpcURL, dateFrom, dateTo)
	if err != nil {
		log.Printf("failed to get events: %v", err)
		msg := tgbotapi.NewMessage(chatID, "Не удалось получить события. Попробуйте чуть позже.")
		attachReplyContext(sourceMessage, &msg)
		if _, sendErr := bot.Send(msg); sendErr != nil {
			log.Printf("failed to send error message: %v", sendErr)
		}
		return
	}

	answer := formatEvents(events, dateFrom, dateTo)
	msg := tgbotapi.NewMessage(chatID, answer)
	msg.ParseMode = tgbotapi.ModeMarkdownV2
	attachReplyContext(sourceMessage, &msg)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("failed to send events message: %v", err)
	}
}

func sendTeamStatus(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message, rpcURL, bearerToken, comission string) {
	if sourceMessage == nil {
		return
	}

	if bearerToken == "" {
		msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, "Не настроен USERS_LIST_BEARER_TOKEN. Обратитесь к администратору бота.")
		attachReplyContext(sourceMessage, &msg)
		if _, err := bot.Send(msg); err != nil {
			log.Printf("failed to send missing token message: %v", err)
		}
		return
	}

	users, err := getAllTeamUsers(rpcURL, bearerToken, comission)
	if err != nil {
		log.Printf("failed to get team users: %v", err)
		msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, "Не удалось получить статус команды. Попробуйте чуть позже.")
		attachReplyContext(sourceMessage, &msg)
		if _, sendErr := bot.Send(msg); sendErr != nil {
			log.Printf("failed to send team status error message: %v", sendErr)
		}
		return
	}

	answer := formatTeamStatus(users, time.Now())
	msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, answer)
	attachReplyContext(sourceMessage, &msg)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("failed to send team status message: %v", err)
	}
}

func attachReplyContext(sourceMessage *tgbotapi.Message, msg *tgbotapi.MessageConfig) {
	if sourceMessage == nil || msg == nil {
		return
	}

	// Replying to the original command keeps messages in the same topic/chat context.
	msg.ReplyToMessageID = sourceMessage.MessageID
	msg.AllowSendingWithoutReply = true
}

func getEvents(rpcURL, dateFrom, dateTo string) ([]event, error) {
	requestPayload := rpcRequest{
		JSONRPC: "2.0",
		Method:  "getEvents",
		Params: rpcRequestBody{
			DateFrom: dateFrom,
			DateTo:   dateTo,
		},
	}

	body, err := json.Marshal(requestPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal request payload: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, rpcURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	var parsed rpcResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	if parsed.Error != nil {
		return nil, errors.New(parsed.Error.Message)
	}

	sort.Slice(parsed.Result, func(i, j int) bool {
		ti, errI := time.Parse(dateLayout, parsed.Result[i].DateFrom)
		tj, errJ := time.Parse(dateLayout, parsed.Result[j].DateFrom)
		if errI != nil || errJ != nil {
			return parsed.Result[i].DateFrom < parsed.Result[j].DateFrom
		}
		return ti.Before(tj)
	})

	return parsed.Result, nil
}

func getAllTeamUsers(rpcURL, bearerToken, comission string) ([]teamUser, error) {
	var (
		page     = 1
		lastPage = 1
		allUsers []teamUser
	)

	client := &http.Client{Timeout: 20 * time.Second}

	for page <= lastPage {
		requestPayload := usersListRequest{
			JSONRPC: "2.0",
			Method:  "getUsersList",
			Params: usersListRequestParam{
				Filters: usersListFilters{Comission: comission},
				Page:    page,
			},
		}

		body, err := json.Marshal(requestPayload)
		if err != nil {
			return nil, fmt.Errorf("marshal users list request payload: %w", err)
		}

		req, err := http.NewRequest(http.MethodPost, rpcURL, bytes.NewReader(body))
		if err != nil {
			return nil, fmt.Errorf("create users list request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+bearerToken)

		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("do users list request on page %d: %w", page, err)
		}

		var parsed usersListResponse
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			return nil, fmt.Errorf("unexpected users list status code on page %d: %d", page, resp.StatusCode)
		}

		if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("decode users list response on page %d: %w", page, err)
		}
		resp.Body.Close()

		if parsed.Error != nil {
			return nil, fmt.Errorf("users list rpc error on page %d: %s", page, parsed.Error.Message)
		}

		allUsers = append(allUsers, parsed.Result.Users...)
		if parsed.Result.LastPage > 0 {
			lastPage = parsed.Result.LastPage
		}
		page++
	}

	return allUsers, nil
}

func formatTeamStatus(users []teamUser, now time.Time) string {
	if len(users) == 0 {
		return "Список команды пуст."
	}

	today, err := time.ParseInLocation(dateLayout, now.Format(dateLayout), now.Location())
	if err != nil {
		today = now
	}
	items := make([]teamStatusItem, 0, len(users))
	for _, user := range users {
		latestHistoryRaw := latestHistoryDate(user.HistoryUpdatingUnionTicket)
		latestHistoryParsed, err := time.ParseInLocation(dateLayout, latestHistoryRaw, now.Location())
		if err != nil {
			latestHistoryParsed = time.Time{}
		}

		items = append(items, teamStatusItem{
			Name:             strings.TrimSpace(user.Name),
			LatestHistoryRaw: latestHistoryRaw,
			LatestHistory:    latestHistoryParsed,
			IsExpired:        latestHistoryParsed.IsZero() || latestHistoryParsed.Before(today),
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].IsExpired != items[j].IsExpired {
			return items[i].IsExpired
		}

		if items[i].LatestHistory.IsZero() && !items[j].LatestHistory.IsZero() {
			return false
		}
		if !items[i].LatestHistory.IsZero() && items[j].LatestHistory.IsZero() {
			return true
		}
		if !items[i].LatestHistory.Equal(items[j].LatestHistory) {
			return items[i].LatestHistory.Before(items[j].LatestHistory)
		}

		return items[i].Name < items[j].Name
	})

	var b strings.Builder
	b.WriteString("Статус команды:\n")
	for _, item := range items {
		statusEmoji := "🟢"
		if item.IsExpired {
			statusEmoji = "🔴"
		}

		name := item.Name
		if name == "" {
			name = "Без имени"
		}
		latestHistory := item.LatestHistoryRaw
		if latestHistory == "" {
			latestHistory = "не указано"
		}

		b.WriteString(fmt.Sprintf("%s - %s - %s\n", statusEmoji, name, latestHistory))
	}

	return strings.TrimSpace(b.String())
}

func latestHistoryDate(historyRaw string) string {
	historyRaw = strings.TrimSpace(historyRaw)
	if historyRaw == "" {
		return ""
	}

	var entries []string
	if err := json.Unmarshal([]byte(historyRaw), &entries); err != nil {
		entries = []string{historyRaw}
	}

	var latest time.Time
	var found bool
	for _, entry := range entries {
		for _, rawDate := range historyDatePattern.FindAllString(entry, -1) {
			parsedDate, err := time.Parse(dateLayout, rawDate)
			if err != nil {
				continue
			}
			if !found || parsedDate.After(latest) {
				latest = parsedDate
				found = true
			}
		}
	}

	if !found {
		return ""
	}

	return latest.Format(dateLayout)
}

func formatEvents(events []event, dateFrom, dateTo string) string {
	period := formatPeriod(dateFrom, dateTo)

	if len(events) == 0 {
		return fmt.Sprintf("На период *%s* событий не найдено\\.", escapeMarkdownV2(period))
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("📅 *События на период %s*\n\n", escapeMarkdownV2(period)))
	for i, item := range events {
		title := strings.TrimSpace(item.Title)
		if title == "" {
			title = "Без названия"
		}

		b.WriteString(fmt.Sprintf(
			"%d\\. *%s*\n🗓 %s\n\n",
			i+1,
			escapeMarkdownV2(title),
			escapeMarkdownV2(formatPeriod(item.DateFrom, item.DateTill)),
		))
	}

	return strings.TrimSpace(b.String())
}

func sendCompliment(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message) {
	if sourceMessage == nil {
		return
	}

	text := randomCompliment()
	msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, text)
	attachReplyContext(sourceMessage, &msg)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("failed to send compliment message: %v", err)
	}
}

func sendQuestionQuiz(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message) {
	if sourceMessage == nil {
		return
	}

	totalQuestions := len(quizQuestions) + len(directQuestions)
	if totalQuestions == 0 {
		msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, "Вопросы пока недоступны. Попробуйте позже.")
		attachReplyContext(sourceMessage, &msg)
		if _, err := bot.Send(msg); err != nil {
			log.Printf("failed to send unavailable question message: %v", err)
		}
		return
	}

	modeIdx, err := randomIndex(totalQuestions)
	if err != nil {
		modeIdx = 0
	}

	if modeIdx >= len(quizQuestions) {
		sendDirectQuestion(bot, sourceMessage)
		return
	}

	question, questionIdx, ok := randomQuizQuestion()
	if !ok {
		sendDirectQuestion(bot, sourceMessage)
		return
	}

	poll := tgbotapi.NewPoll(
		sourceMessage.Chat.ID,
		question.Text,
		"Да",
		"Нет",
	)
	poll.Type = "quiz"
	if question.Answer {
		poll.CorrectOptionID = 0
	} else {
		poll.CorrectOptionID = 1
	}
	poll.IsAnonymous = false
	poll.ReplyToMessageID = sourceMessage.MessageID
	poll.AllowSendingWithoutReply = true
	if strings.TrimSpace(question.Hint) != "" {
		poll.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(
			tgbotapi.NewInlineKeyboardRow(
				tgbotapi.NewInlineKeyboardButtonData(
					"Показать комментарий",
					fmt.Sprintf("%s%d", showQuizHintCallbackPrefix, questionIdx),
				),
			),
		)
	}

	sentPoll, err := bot.Send(poll)
	if err != nil {
		log.Printf("failed to send quiz poll: %v", err)
		return
	}

	_ = sentPoll
}

func sendDirectQuestion(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message) {
	question, questionIdx, ok := randomDirectQuestion()
	if !ok {
		msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, "Вопросы пока недоступны. Попробуйте позже.")
		attachReplyContext(sourceMessage, &msg)
		if _, err := bot.Send(msg); err != nil {
			log.Printf("failed to send unavailable direct question message: %v", err)
		}
		return
	}

	msg := tgbotapi.NewMessage(
		sourceMessage.Chat.ID,
		fmt.Sprintf(
			"❓ *Вопрос:*\n%s",
			escapeMarkdownV2(question.Text),
		),
	)
	msg.ParseMode = tgbotapi.ModeMarkdownV2
	msg.ReplyMarkup = tgbotapi.NewInlineKeyboardMarkup(
		tgbotapi.NewInlineKeyboardRow(
			tgbotapi.NewInlineKeyboardButtonData(
				"Показать ответ",
				fmt.Sprintf("%s%d", showDirectAnswerCallbackPrefix, questionIdx),
			),
		),
	)
	attachReplyContext(sourceMessage, &msg)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("failed to send direct question: %v", err)
	}
}

func handleCallbackQuery(bot *tgbotapi.BotAPI, query *tgbotapi.CallbackQuery) {
	if query == nil {
		return
	}

	data := strings.TrimSpace(query.Data)
	switch {
	case strings.HasPrefix(data, showDirectAnswerCallbackPrefix):
		handleDirectAnswerCallback(bot, query, data)
	case strings.HasPrefix(data, showQuizHintCallbackPrefix):
		handleQuizHintCallback(bot, query, data)
	default:
		return
	}
}

func handleDirectAnswerCallback(bot *tgbotapi.BotAPI, query *tgbotapi.CallbackQuery, data string) {
	idxRaw := strings.TrimPrefix(data, showDirectAnswerCallbackPrefix)
	idx, err := strconv.Atoi(idxRaw)
	if err != nil || idx < 0 || idx >= len(directQuestions) {
		sendCallbackAlert(bot, query.ID, "Не удалось найти ответ")
		return
	}

	answerText := strings.TrimSpace(directQuestions[idx].Answer)
	if answerText == "" {
		answerText = "Ответ пустой"
	}

	// Telegram callback text is limited to 200 symbols.
	callbackText := "Ответ: " + answerText
	runes := []rune(callbackText)
	if len(runes) > 200 {
		callbackText = string(runes[:197]) + "..."
	}

	sendCallbackAlert(bot, query.ID, callbackText)
}

func handleQuizHintCallback(bot *tgbotapi.BotAPI, query *tgbotapi.CallbackQuery, data string) {
	idxRaw := strings.TrimPrefix(data, showQuizHintCallbackPrefix)
	idx, err := strconv.Atoi(idxRaw)
	if err != nil || idx < 0 || idx >= len(quizQuestions) {
		sendCallbackAlert(bot, query.ID, "Не удалось найти подсказку")
		return
	}

	hintText := strings.TrimSpace(quizQuestions[idx].Hint)
	if hintText == "" {
		hintText = "Подсказка отсутствует"
	}

	callbackText := "Подсказка: " + hintText
	runes := []rune(callbackText)
	if len(runes) > 200 {
		callbackText = string(runes[:197]) + "..."
	}

	sendCallbackAlert(bot, query.ID, callbackText)
}

func sendCallbackAlert(bot *tgbotapi.BotAPI, callbackID, text string) {
	if bot == nil || strings.TrimSpace(callbackID) == "" {
		return
	}

	answerCallback := tgbotapi.NewCallback(callbackID, text)
	answerCallback.ShowAlert = true
	if _, err := bot.Request(answerCallback); err != nil {
		log.Printf("failed to answer callback query: %v", err)
	}
}

func sendAbout(bot *tgbotapi.BotAPI, sourceMessage *tgbotapi.Message) {
	if sourceMessage == nil {
		return
	}

	text := "Привет! Я Вова, личный советник самого лучшего профбюро в мире.\n" +
		"Я подскажу по событиям, подниму настроение комплиментом и задам вопрос-да/нет.\n\n" +
		"Продукт профессионального офиса профбюро Высшей IT-школы."
	msg := tgbotapi.NewMessage(sourceMessage.Chat.ID, text)
	attachReplyContext(sourceMessage, &msg)
	if _, err := bot.Send(msg); err != nil {
		log.Printf("failed to send about message: %v", err)
	}
}

func randomCompliment() string {
	if len(compliments) == 0 {
		return "Профбюро Высшей IT-школы — настоящая команда мечты!"
	}

	idx, err := randomIndex(len(compliments))
	if err != nil {
		return compliments[0]
	}

	return compliments[idx]
}

func randomQuizQuestion() (quizQuestion, int, bool) {
	if len(quizQuestions) == 0 {
		return quizQuestion{}, -1, false
	}

	idx, err := randomIndex(len(quizQuestions))
	if err != nil {
		return quizQuestions[0], 0, true
	}

	return quizQuestions[idx], idx, true
}

func randomDirectQuestion() (directQuestion, int, bool) {
	if len(directQuestions) == 0 {
		return directQuestion{}, -1, false
	}

	idx, err := randomIndex(len(directQuestions))
	if err != nil {
		return directQuestions[0], 0, true
	}

	return directQuestions[idx], idx, true
}

func randomIndex(limit int) (int, error) {
	if limit <= 0 {
		return 0, errors.New("limit must be positive")
	}

	n, err := rand.Int(rand.Reader, big.NewInt(int64(limit)))
	if err != nil {
		return 0, err
	}

	return int(n.Int64()), nil
}

func generateCompliments() []string {
	leaderOpenings := []string{
		"Профбюро Высшей IT-школы после победы в конкурсе \"Ты-Лидер\" стало вдохновением для всего университета.",
		"Победа Профбюро Высшей IT-школы в конкурсе \"Ты-Лидер\" доказала силу вашей команды.",
		"Конкурс \"Ты-Лидер\" вы покорили так ярко, что Профбюро Высшей IT-школы теперь пример для многих.",
		"После триумфа в \"Ты-Лидер\" Профбюро Высшей IT-школы зазвучало еще громче и увереннее.",
		"Победа в \"Ты-Лидер\" показала, что Профбюро Высшей IT-школы умеет превращать идеи в результат.",
		"Именно Профбюро Высшей IT-школы взяло победу в \"Ты-Лидер\" — и это абсолютно заслуженно.",
		"С победой в конкурсе \"Ты-Лидер\" Профбюро Высшей IT-школы подтвердило свой высокий уровень.",
		"Выиграв \"Ты-Лидер\", Профбюро Высшей IT-школы продемонстрировало настоящий командный характер.",
		"Победа Профбюро Высшей IT-школы в \"Ты-Лидер\" — это история про талант, труд и лидерство.",
		"После победы в \"Ты-Лидер\" Профбюро Высшей IT-школы стало символом уверенного движения вперед.",
	}

	leaderEndings := []string{
		"Ваша энергия заряжает каждого вокруг.",
		"Вы задаете планку качества и вовлеченности.",
		"Ваш пример мотивирует не останавливаться на достигнутом.",
		"Вы показываете, как выглядит настоящее студенческое лидерство.",
		"Ваш успех — гордость Высшей IT-школы.",
	}

	generalOpenings := []string{
		"Профбюро Высшей IT-школы — команда, которая умеет делать студенческую жизнь ярче.",
		"У Профбюро Высшей IT-школы невероятный талант объединять людей вокруг крутых инициатив.",
		"Профбюро Высшей IT-школы всегда впечатляет вниманием к деталям и заботой о студентах.",
		"Каждый проект Профбюро Высшей IT-школы чувствуется как работа профессионалов.",
		"Профбюро Высшей IT-школы уверенно превращает хорошие идеи в реальные изменения.",
		"Профбюро Высшей IT-школы создаёт атмосферу, в которой хочется расти и участвовать.",
		"Профбюро Высшей IT-школы демонстрирует отличный баланс креатива и системности.",
		"Профбюро Высшей IT-школы — это команда, которую искренне уважают за результат.",
		"С Профбюро Высшей IT-школы всегда видно, как много могут сделать инициативные студенты.",
		"Профбюро Высшей IT-школы стабильно держит высокий уровень во всем, за что берется.",
	}

	generalEndings := []string{
		"Вы вдохновляете своим подходом и ответственностью.",
		"С вами у студенческого сообщества всегда есть сильная опора.",
		"Ваш вклад в жизнь ВИТШ действительно огромен.",
		"Вы делаете важные вещи красиво, точно и с душой.",
		"Вы по-настоящему меняете среду к лучшему.",
	}

	result := make([]string, 0, 100)
	for _, opening := range leaderOpenings {
		for _, ending := range leaderEndings {
			result = append(result, opening+" "+ending)
		}
	}

	for _, opening := range generalOpenings {
		for _, ending := range generalEndings {
			result = append(result, opening+" "+ending)
		}
	}

	return result
}

func parseQuizQuestions() []quizQuestion {
	rawQuestions := []string{
		"Количество вакантных бюджетных мест определяется не менее одного раза в год — нет (не менее двух раз в год, приказ МОН 822, от 28.08.2023)",
		"Член КРК может является членом профсоюзного комитета — нет (устав Профосюза)",
		"Действующая редакция положения об СКС Профсоюза была принята в 2018 году — да (положение об СКС)",
		"Верно ли, что допускается совмещение должностей ректора и президента общественной организации — нет (ФЗ 273 «Об образовании», статья 51)",
		"В Российской Федерации установлено 3 уровня общего образования — нет (ФЗ 273 «Об образовании», статья 10: дошкольное, начальное, основное, среднее)",
		"Организации, осуществляющую образовательную деятельность, НЕ вправе устанавливать требования к одежде обучающихся, в том числе требования к её общему виду, цвету, фасону, видам одежды обучающихся, знакам отличия, и правила её ношения, если иное не установлено настоящей статьёй — нет (ФЗ 273, статья 38)",
		"Верно ли, что 1 апреля 2024 года был продлён срок действия отраслевого соглашения между Минобрнауки и Общероссийским Профсоюзом образования — да",
		"В статье 52 федерального закона «Об образовании» в Российской Федерации прописано возникновение образовательных отношений  — нет (в 53 статье)",
		"Приоритетность перехода обучающихся с платного обучения на обучение за счёт средств бюджетных ассигнований либо за счёт собственных средств образовательной организации устанавливается Комиссией образовательной организации — да ( приказ МОН 822, от 28.08.2023)",
		"Председателем ФНПР является Шмаков Михаил Викторович — нет (он президент, Черногаев Сергей Иванович — председатель)",
		"Максимальный размер Микрогрантов в 2025 году составил 300 тысяч рублей — да",
		"Культурной столицей России в 2025 году является город Омск — нет (был Грозный, Омск в 2026 году)",
		"В 5 сезоне студенческого проекта «Твой ход» есть 5 треков — да (делаю, определяю, открываю, вдохновляю, твой ход староста), tvoyhod.online",
		"Верно ли, что Омельчук Алексей Владимирович является заместителем министра науки и Высшего образования в РФ? — да",
		"К освоению программ магистратуры допускаются лица, имеющие высшее образование любого уровня — да",
		"Проведение дератизации в общежитиях должно проводится не реже одного раза в год — нет (раз в месяц)",
		"Периодическим печатным изданием Профсоюза является газета «Профсоюзная среда» — да (Газета «Профсоюзная среда»)",
		"В настоящее время в Российской Федерации 9 федеральных округов — нет",
		"Договор найма жилого помещения в общежитии продляется ежегодно — нет",
		"ФАДМ и Росмолодежь это одно и то же? — да (ФАДМ и Росмолодежь — это одно и то же)",
		"Порядок назначения ГАС и ГСС указан в приказе Минобрнауки 1390 — нет",
		"На 10 съезде профсоюза была избрана президентом Меркулова — да",
		"Размер платы за проживание в общежитии включает в себя расходы, связанные с обеспечением безопасности проживания студентов — нет",
		"Председателем правления Движения Первых является Орлов Артур Валерьевич — да",
		"Основанием для прекращения образовательных отношений является распорядительный акт руководителя образовательной организации — да",
		"Норматив ГАС студента высшего образования составляет 1448 рублей — нет",
		"С 1 сентября 2025 года лучшие студенты педагогических вузов смогут получать стипендии Макаренко, Сухомлинского, Карамзина, Ушинского и Выготского — да",
		"Нахождение студента в академическом отпуске не является основанием для прекращения выплаты государственной социальной стипендии — да",
		"Документом о высшем образовании является диплом — да",
		"Являются ли обязательными для обучения элективные дисциплины при освоении образовательной программы — да",
		"Функции и полномочия учредителя ТГУ осуществляет Минобрнауки — нет",
		"Основные права профсоюзов закреплены в ФЗ 10 — да",
		"В ФЗ 273 закреплено 6 видов стипендий — нет",
		"В учебном плане должны быть определены часть или объем учебного предмета, курса, дисциплины, а также промежуточная аттестация — да",
		"Студент, потерявший в период обучения обоих или единственного родителя, относится к категории получателей ГСС — да",
		"Влияет ли получение отметки «удовлетворительно» в итоговой аттестации на возможность получения ПГАС — нет",
		"Аспиранты имеют право на получение материальной помощи из средств стипендиального фонда — да",
		"Студент контрактной формы обучения может получать стипендию — да",
		"Профсоюзный взнос можно взимать из материальной помощи, выплаченной из бюджетных средств — нет",
		"Статья 37 ФЗ 273 посвящена стипендиям и другим денежным выплатам — нет",
		"Повторную промежуточную аттестацию можно пройти в период каникул — да",
		"Во время нахождения студента в академическом отпуске плата за образование не взимается — да",
		"Студенту, которому вынесли выговор, запрещается участвовать в конкурсе на получение ПГАС — нет",
		"День преподавателя высшей школы празднуется 17 ноября — нет",
		"В 2025 году СКС Профсоюза отметил свой 25-летний юбилей — нет",
		"Самая крупная программа со скидками для студентов — членов Профсоюза называется «СКС РФ» — нет",
		"Юридический адрес Общероссийского Профсоюза образования — город Москва, улица Бутлерова, 17 — да",
		"Одним из приоритетных направлений деятельности Профсоюза на 2025 год является защита прав и интересов студентов — да",
		"СКС Профсоюза образования был создан Профсоюзом образования 21 мая 1998 года — нет",
		"Старт предвыборной кампании ОВК проводится после подачи документов в профбюро ППОС ТГУ, а также не позднее 14 дней до даты проведения ОВК — нет (не позднее 10 дней)",
		"В ФЗ 273 содержится 101 статья — нет",
		"В РФ установлены следующие виды стипендий: ГАС, ГСС, стипендии аспирантам, ординаторам, ассистентам-стажерам, стипендии Президента и Правительства, именные стипендии и стипендии от физических и юридических лиц, направивших на обучение — нет (ГАС, ГСС, аспирантам, ординаторам, ассистентам-стажерам, Правительства, именные, от юрлиц и физлиц, направивших на обучение)",
		"Для всех видов аудиторных занятий академический час устанавливается продолжительностью 45 минут — да",
		"Последние изменения в Устав ТГУ были утверждены Минобрнауки 28 мая 2025 года — да (28 мая 2025 года)",
		"Профбюро действует на основании ФЗ №10, Устава Профсоюза и Примерного положения о структурных подразделениях — да (ФЗ-10, Устав Профсоюза, Примерное положение о структурных подразделениях ППО)",
		"Материальная помощь ППОС ТГУ может быть оказана студентам при условии членства в Профсоюзе не менее 4 месяцев и регулярной уплаты взносов — нет (не менее 3 месяцев)",
		"В статье 34 ФЗ 273 перечислены основные права обучающихся — да",
		"Состав СКС Профсоюза формируется из числа студентов путем делегирования представителей — да (ППОС объединенных вузов делегируют по одному представителю)",
		"Голов Владимир Александрович был выбран в качестве председателя в апреле 2022 года — да (в апреле 2022 года)",
		"В 2028 году ТГУ исполняется 150 лет — да (снят с розыгрыша, учитывать как да)",
		"Полное наименование НИ ТГУ указано корректно в официальных документах — да",
		"Во Всероссийском конкурсе фото-видео материалов «За это я люблю Россию» работы принимаются по 9 номинациям — да (9 номинаций)",
		"Профгруппа — это первичное звено структурного подразделения ППОС ТГУ, формируемое по производственному признаку на основе одной или нескольких академических групп — да",
		"Меркулова, президент Профсоюза, избрана 25 марта 2025 года на X съезде в Москве — нет (съезд состоялся 19 марта, а не 25)",
		"Цель департамента социального проектирования — организация эффективной работы в области социального проектирования структурных подразделений ППОС ТГУ через координацию деятельности и обучение членов — да",
		"В сентябре 2025 года ППОС ТГУ и структурными подразделениями проведено 69 мероприятий для членов Профсоюза — нет (71 мероприятие)",
		"Зубкова была специалистом ППОС ТГУ с октября 2004 по август 2025 года — да (Мария Игоревна, с октября 2004 по август 2025)",
		"С сентября 2025 года студенты РФ получают повышение стипендии на 8%, что соответствует уровню инфляции — нет (повышение на 8%, но формулировка неверна)",
		"ИК ППОС ТГУ 5 раз занимал первое место на Кубке комиссий ППОС ТГУ — нет",
		"Сервис «ПрофПлюс» — система лояльности для студентов и членов общественных организаций, предоставляющая повышенные корпоративные скидки и полезные сервисы — да",
		"В состав СКС Профсоюза входит 8 федеральных округов РФ — да (8 федеральных округов)",
	}

	rawQuestionPairs := strings.TrimSpace(`
Победителями конкурса «Студенческий лидер» в последние 2 года становились представители одного региона
Да
Аширов Денис Валерьевич является ВРИО руководителя ФАДМ
Нет
Собрание первичной профсоюзной организации считается правомочным при участии не менее двух третей членов Профсоюза
Нет, более половины
Седых Вячеслав Сергеевич являлся вторым по счету председателем СКС Профсоюза
Нет, Седых Вячеслав Евгеньевич
Шабельник Виктор Владимирович является членом Исполкома Общероссийского Профсоюза образования
Да
Согласно Уставу Общероссийского Профсоюза образования, для избрания в профсоюзный комитет необходимо в обязательном порядке являться профгруппоргом
Нет
Культурной столицей России 2024 является Нижний Новгород
Да
Коллективный договор между образовательной организацией и первичной профсоюзной организацией может быть заключен на 4 года
Нет, не более чем на 3 года
Выпускная квалификационная работа может быть написана совместно несколькими обучающимися
Да
Обучающимся, находящимся в академическом отпуске по медицинским показаниям, назначаются и выплачиваются ежемесячные компенсационные выплаты
Нет
Положение о Всероссийском конкурсе «Студенческий лидер» утверждено Президиумом СКС Профсоюза
Нет, Исполкомом Профсоюза
В 2026 году День молодежи пройдет 28 июня
Нет, 27 июня
Галина Ивановна Меркулова была впервые избрана Председателем Профсоюза в 2002 году
Нет, в 2003
В 2025 году в Премию СКС Профсоюза входило 5 индивидуальных и 10 коллективных номинаций
Нет, 4 индивидуальных и 11 коллективных
Санитарно-эпидемиологические требования к условиям проживания в жилых зданиях и помещениях утверждены постановлением руководителя Роскомнадзора
Нет, постановлением главного государственного врача
Нагрудный знак Профсоюза «За активную работу в первичной профсоюзной организации студентов» носится на левой стороне груди
Нет, на правой
Профсоюзный комитет первичной профсоюзной организации определяет норму представительства на конференции этой ППО
Да
Разногласия между КРК Профсоюза и выборным органом Профсоюза рассматриваются и разрешаются Съездом Профсоюза
Да
Все окружные этапы «Студенческого лидера» 2024 года проводились в июле
Нет
Для участия в конкурсе на стипендию Президента РФ по приоритетным направлениям студентам 2 курса необходимо иметь средний балл не менее 4,5 за 2 последние промежуточные аттестации
Да
Председателем Общероссийского Профсоюза образования является Меркулова Галина Ивановна
Да
Всемирный фестиваль молодежи и студентов состоится в 2024 году в городе Сочи
Нет, в Сириусе
С момента создания СКС Профсоюза было избрано 3 председателя
Нет, 5 (Вадим Николаевич Дудин, Седых Вячеслав Евгеньевич, Марченко Владимир Леонидович, Шабельник Виктор Владимирович, Сафаров Зафар Зафарович)
Профсоюзный комитет обеспечивает своевременное и полное перечисление членских профсоюзных взносов в вышестоящие профсоюзные органы
Да
Дети участников СВО, обучающиеся на платной основе, имеют право перехода на бюджет даже при отсутствии вакантных бюджетных мест на своем направлении подготовки
Нет, только студенты — участники СВО
Врио директора департамента государственной молодежной политики и воспитательной деятельности Минобрнауки России является Покровский Дмитрий Евгеньевич
Нет
Студенты, имеющие достижения в области микроэлектроники, могут претендовать на стипендию имени Лихачева
Нет, имени Камиля Валиева
Молодежными столицами РФ в 2026 году стали Пермь и Омск
Нет, Смоленск
Международный день студента отмечается 25 января
Нет, 17 ноября
Федеральный закон №273 «Об образовании в РФ» вступил в силу 1 сентября 2012 года
Нет, 1 сентября 2013
X Съезд Профессионального союза сотрудников народного образования и науки Российской Федерации состоялся 19 марта 2025 года
Нет
Студент обязан ликвидировать академическую задолженность до конца учебного года
Нет
Вносить изменения в Устав Профсоюза имеет право председатель Профсоюза
Нет
Документ найма жилого специализированного помещения со студентом заключается на весь период обучения
Да
Дисциплинарное взыскание может быть вынесено по отношению к обучающемуся, находящемуся на каникулах
Нет
В 2025 году Общероссийскому Профсоюзу образования исполнилось 35 лет
Да
Лицо, состоящее на учете в первичной организации Профсоюза, соблюдающее Устав Профсоюза и уплачивающее членские профсоюзные взносы — это профсоюзный актив
Нет
Первичное звено Профсоюза — это профгруппа
Да
День российского флага отмечается 22 августа
Да
Нормативы государственной академической стипендии закреплены в Постановлении Правительства РФ от 17 декабря 2016 г. №1390
Да
Приложение, позволяющее студентам — членам Профсоюза пользоваться скидками, называется «СКС Бонус»
Нет
Заселение в студенческое общежитие происходит на основании приказа о вселении, договора найма, паспорта и справки о состоянии здоровья
Да
Шабельник Виктор Владимирович — председатель Общероссийского Профсоюза образования
Нет
В России к молодежи относятся граждане от 14 до 35 лет
Да
Иностранные студенты не могут получать государственную социальную стипендию
Да
В магистратуру можно поступить с любым высшим образованием
Да
Образовательная организация высшего образования обязана выдать первокурснику студенческий билет и зачетную книжку бесплатно
Да
В федеральном законе «Об образовании в РФ» 111 статей
Да
Студент может взять академический отпуск только один раз за период обучения
Нет
Обучающийся, имеющий академическую задолженность, вправе пересдавать одну и ту же дисциплину не более трех раз
Нет
Профсоюзный стаж исчисляется с момента подписания заявления на вступление в Профсоюз
Да
Диплом недействителен без приложения к нему
Нет
Томская область была образована 13 августа 1944 года
Да
Повышенная государственная академическая стипендия студентам назначается по пяти направлениям деятельности
Да
В состав Сибирского федерального округа входит две республики
Нет
Материальная поддержка из средств стипендиального фонда образовательной организации облагается НДФЛ 13%
Нет
Для предоставления академического отпуска в обязательном порядке необходимо предоставить документ, удостоверяющий причину его получения
Нет
В Общероссийский Профсоюз образования можно вступить с 14 лет
Да
День молодежи в России празднуется в последнюю субботу августа
Нет
Дистанционные образовательные технологии могут применяться при очной форме обучения
Да
Права и обязанности обучающихся прописаны в Уставе образовательной организации
Нет
Программа лояльности Общероссийского Профсоюза образования называется «ПрофПлюс»
Да
Переход студента с платной формы обучения на бесплатную возможен уже после первой промежуточной аттестации
Да
Все профсоюзы пользуются равными правами
Да
Общероссийский Профсоюз образования строится по производственно-территориальному признаку
Да
Государственная итоговая аттестация проводится в форме государственного экзамена и/или защиты ВКР
Да
Председатель первичной профсоюзной организации избирается на 5 лет
Да
К видам поощрения членов Профсоюза относится награждение ценным подарком
Да
Для получения диплома с отличием требуется иметь не менее 70% оценок «отлично»
Нет
Устав Общероссийского Профсоюза образования в текущей редакции принят 19 марта 2025 года
Да
Выселение из общежития является мерой дисциплинарного взыскания
Нет
Уровень знаний, умений, навыков и компетенций, характеризующий подготовленность к выполнению профессиональной деятельности, — это квалификация
Да
Статьи 34 и 43 Федерального закона «Об образовании в РФ» устанавливают права и обязанности обучающихся
Да
Студент, находящийся в академическом отпуске, может ходить на пары
Нет
Студент, закончивший бакалавриат и получивший диплом, может получать стипендию в последующие летние месяцы
Да
Прекращение учебы является основанием для прекращения договора найма жилого помещения в общежитии
Да
Студента имеют право выселить из общежития за несоблюдение комендантского часа
Нет
Коллегиальный орган управления вузом — это ректорат
Нет
Студенты, обучающиеся на платной основе, не могут получать никакие виды стипендий
Нет
Размер государственной академической стипендии не может быть выше размера государственной социальной стипендии
Нет
Иностранные граждане и лица без гражданства, проживающие в РФ, могут состоять в российских профсоюзах
Да
Во время академического отпуска со студента взимается плата за обучение
Нет
Размер стипендии Президента РФ составляет 25 000 рублей
Нет
Государственная социальная стипендия назначается с первого числа месяца, следующего за месяцем подачи подтверждающего документа
Нет
Численность студентов, получающих ПГАС, может превышать 10% числа студентов, получающих ГАС
Нет
Забота о сохранении и укреплении здоровья является обязанностью обучающихся
Да
В Российской Федерации существуют три формы получения образования
Нет
Максимальное количество человек, которые могут проживать в комнате площадью 17 кв. м — 2 человека
Да
К структурным подразделениям первичной профсоюзной организации относятся профгруппа и профбюро
Нет
ППОС является структурным подразделением СКС РФ
Нет
ППОС обязана участвовать в деятельности ученого совета
Нет
Солодилова Лариса Александровна третий по счету председатель профсоюза образования
Да
Обучающийся, имеющий академическую задолженность, вправе пересдавать дисциплину 3 раза
Нет
Дмитрий Николаевич Чернышенко является куратором национального проекта молодежь и дети
Да
Адресная строка всероссийской программы развития студенческих объединений ПроЛидер называется "Пролидер.РФ"
Да
Выплата ГАС прекращается первого числа месяца, следующего за месяцем получения оценки удовл
Нет
Проебал. Много дат
Нет
Диапазон допустимой температуры в холодный период года в жилых комнатах студенческих общежитий составляет 20-22 градуса
Нет
Жуков Георгий Константинович четырежды герой СССР
Да
Указ Президента РФ номер 309 от 7.05.2024 года называется "О национальных целях развития РФ на период до 2030 и на перспективу до 2036 года"
Нет
С президентом профсоюза заключается срочный трудовой договор
Да
Граждане РФ до 23 лет могут воспользоваться скидкой 25 процентов по программе лояльности РЖД Бонус для студентов, оформив ее через мобильное приложение СКС РФ
Да
Студентам первого курса, обучающимся на очной форме обучения, выплачивается ГАС с начала и до конца учебного года
Нет
Национальный день донора отмечается 20 апреля
Да
`)

	result := make([]quizQuestion, 0, len(rawQuestions))
	for _, raw := range rawQuestions {
		question, ok := parseSingleQuizQuestion(raw)
		if !ok {
			log.Printf("skip malformed quiz question: %q", raw)
			continue
		}
		result = append(result, question)
	}

	result = append(result, parseQuizQuestionPairs(rawQuestionPairs)...)

	return result
}

func parseQuizQuestionPairs(raw string) []quizQuestion {
	lines := strings.Split(raw, "\n")
	filtered := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		filtered = append(filtered, trimmed)
	}

	if len(filtered)%2 != 0 {
		log.Printf("skip malformed quiz question pairs: odd number of lines (%d)", len(filtered))
		filtered = filtered[:len(filtered)-1]
	}

	result := make([]quizQuestion, 0, len(filtered)/2)
	for i := 0; i+1 < len(filtered); i += 2 {
		combined := fmt.Sprintf("%s — %s", filtered[i], filtered[i+1])
		question, ok := parseSingleQuizQuestion(combined)
		if !ok {
			log.Printf("skip malformed quiz question pair: %q / %q", filtered[i], filtered[i+1])
			continue
		}
		result = append(result, question)
	}

	return result
}

func parseDirectQuestions() []directQuestion {
	raw := strings.TrimSpace(`
Какой минимальный процент делегатов конференции первичной организации профсоюза должен проголосовать, чтобы избрание председателя состоялось?
52%

Какой орган профсоюза утвердил примерное положение о структурных подразделениях первичной профсоюзной организации?
Исполнительный комитет

Сколько членов профбюро могут входить в состав Профсоюзного комитета?
сколько угодно

Как называется постоянно действующий выборный коллегиальный руководящий орган в Профсоюзе?
Центральный совет

Не позднее какого срока делегатам Съезда Профсоюза сообщаются дата, время и место созыва?
месяц

Раз в сколько лет проводится Конференция первичной организации Профсоюза?
5 лет

Через какое время после выхода из профсоюза студент может вступить в него вновь?
1,5 года

Как называются члены Профсоюза, выполняющие профсоюзную работу и не состоящие в трудовых отношениях с Профсоюзом, организацией Профсоюза?
профсоюзный актив

Как называется первичное звено Профсоюза?
профгруппа

Каким органом утверждается Устав Профсоюза?
съезд

Назовите лицо, состоящее на учете в первичной организации Профсоюза, соблюдающее Устав Профсоюза и уплачивающее членские профсоюзные взносы
член Профсоюза

С какой периодичностью должны проводиться заседания профсоюзного комитета?
не реже раза в 3 месяца

Обязана ли организация Профсоюза (первичная, территориальная и пр.) регистрироваться как юридическое лицо?
нет

Напишите номер ФЗ о профессиональных союзах, их правах и гарантиях деятельности
10

Какой орган утверждает сметы доходов и расходов первички на календарный год?
профком

Коллегиальный исполнительный орган первичной профсоюзной организации студентов
президиум

Изобразите эмблему студенческого координационного совета
пятилистник

Напишите фамилию председателя Общероссийского Профсоюза образования
Солодилова

Как называется группа студенческого координационного совета СФО
СКС Профсоюза | Сибирь

Какое минимальное количество членов Профсоюза необходимо для создания профсоюзной организации
3

На какой срок избирается председатель Профсоюзной организации?
5 лет

Когда отмечается день молодежи в 2026 г
27 июня

Каким документом регламентируется правовая основа образовательной деятельности в Российской Федерации
ФЗ Об образовании 273

По какому принципу строится организационная структура Профсоюза?
производственно-территориальный

В профсоюзной группе собрание должно пройти 23 апреля. Назовите дату оповещения о собрании, если группа в последний момент вспомнила о нормах, указанных в Уставе Общероссийского Профсоюза образования
18 апреля (5 дней)

С какого возраста можно вступить в Общероссийский Профсоюз образования?
14 лет

Назовите выборный коллегиальный представительный орган, осуществляющий общее руководством вузом?
ученый совет

Когда отмечается День международной солидарности трудящихся?
1 мая

В какой форме принимаются решения председателя первичной организации Профсоюза?
распоряжение

Какой выборный орган Профсоюза вправе прекратить деятельность СКС Профсоюза?
Исполнительный комитет

В течение какого времени профсоюзная организация обязана провести выборы председателя взамен выбывшего?
6 месяцев

Что может быть предоставлено студенту в связи с невозможностью освоения им образовательной программы?
академический отпуск

Как называется проект по введению единого электронного профсоюзного билета, автоматизации учета членов Профсоюза и сбора статистических данных в региональных организациях Профсоюза?
Цифровой Профсоюз

Как называется профсоюзная организация, на учете в которой состоят до 15 членов Профсоюза?
малочисленная

Напишите фамилию руководителя Федерального агентства по делам молодежи
Гуров

Кто определяет льготный размер членского профсоюзного взноса для студентов-контрактников?
профсоюзный комитет

Напишите университет, в котором работает председатель СКС Профсоюза
МИСИС (Москва)

Сколько лет в этому году исполнится СКС Профсоюза?
27 лет

Имеют ли право принимать участие в конкурсе на лучшее профбюро «Ты лидер» финалисты Всероссийского конкурса «Студенческий лидер»?
нет

Назовите фамилии членов президиума СКС Профсоюза, представляющих Сибирь и Дальний Восток
Прокопович, Зонова, Ачибасов, Кузнецов

Какой орган избирает заместителя председателя ППО
Профсоюзный комитет

Как называется официальный канал в телеграме председателя СКС Профсоюза?
СафарOFF/ON

Перечислите документы, регулирующие воспитательную работу в вузе, которые являются частью основных профессиональных образовательных программ
Рабочая программа и календарный план

Какой документ устанавливает право вуза выдавать дипломы государственного образца
Свидетельство о гос. аккредитации

Перечислите меры дисциплинарного воздействия на обучающихся вуза
Замечание, выговор, отчисление

Назовите дату и номер приказа Минобрнауки России, регулирующего переход с платной формы обучения на бесплатное
№822 от 28 августа 2023

На основании какого документа действует председатель профкома?
Устав

Назовите максимально возможное количество заместителей председателя ППО
Не установлено

Назовите обязательное условие для того чтобы быть избранным председателем ППО
Членство в Профсоюзе

Назовите фамилию председателя комитета по молодежной политике Госдумы Федерального Собрания Российской Федерации
Метелев

Назовите высший коллегиальный орган первичной организации профсоюза?
Собрание (конференция)

Назовите единоличный исполнительный орган первичной организации Профсоюза?
Председатель

Какой процент голосов делегатов конференции первичной организации Профсоюза является квалифицированным большинством?
52%

По требованию какого количества членов Профсоюза должна быть созвана внеочередная отчетно-выборная конференция первичной организации Профсоюза?
1/3 членов Профсоюза

Каким документом назначается стипендия Президента Российской Федерации?
Приказ Минобрнауки РФ

Перечислите формы обучения, установленные ФЗ «Об образовании»
Очная, заочная, очно-заочная

Расшифруйте аббревиатуру СКС
Студенческий координационный совет

Назовите полное наименование Общероссийского Профсоюза образования
Профессиональный союз работников народного образования и науки Российской Федерации

Какой орган утверждает Устав Профсоюза?
Съезд

В каком документе можно найти информацию о нормативах жилой площади на одного человека, проживающего в студенческом общежитии?
Жилищный кодекс

Что является первичным звеном первичной профсоюзной организации?
Профгруппа

Профбюро какого университета представляло Сибирский федеральный округ на Всероссийском конкурсе на лучшее профбюро «ТЫ — лидер» 2025?
КемГУ

Перечислите области деятельности, за достижения в которых можно получить ПГАС
Учебная, научно-исследовательская, общественная, спортивная, культурно-творческая

В каком документе прописаны права и обязанности студентов?
Локальный акт организации

Назовите номер закона о молодежной политике в Российской Федерации
489

Что изображено на эмблеме Общероссийского Профсоюза образования?
Пятилистник и книга

Какие существуют меры общественного взыскания за нарушение уставных обязанностей членом Профсоюза?
Предупреждение, выговор, исключение

Годом чего объявлен 2026 год в России?
Год единства народов

Сколько типов образовательных организаций установлено в ФЗ «Об образовании»?
6

Назовите ФИО председателя СКС Сибирского федерального округа
Ачибасов

Уровень знаний, умений, навыков и компетенций, характеризующий подготовленность к профессиональной деятельности
Квалификация

Сколько глав в Уставе Профсоюза?
12

Как расшифровывается аббревиатура ФАДМ?
Федеральное агентство по делам молодежи

На какой срок избираются органы СКС Профсоюза?
2 года

Как называется Всероссийская медиашкола от СКС Профсоюза?
Точка сбора

На какой максимальный срок можно уйти в академический отпуск?
2 года

Какой орган является высшим органом Профсоюза?
Съезд

Сколько лет исполняется конкурсу «Студенческий лидер» в 2026 году?
24

Как называется выборный коллегиальный исполнительный орган профсоюзной организации структурного подразделения образовательной организации?
Профбюро

Напишите фамилию последнего избранного председателя ОПО
Шабельник

Какого направления деятельности для получения ПГАС не хватает в ряду: учебная, ?, спортивная?
Научно-исследовательская

Неуплата членских профсоюзных взносов в течение какого периода подряд является основанием для исключения из Профсоюза?
6 месяцев

На чье имя студент пишет заявление о вступлении в Профсоюз?
Председателя ППО

Какой орган утверждает образцы студенческого билета и зачетной книжки для студентов?
Министерство науки РФ

Напишите номер приказа министерства науки, регулирующего предоставление академического отпуска учащимся
303

В течение какого срока перед наложением дисциплинарного взыскания студент должен предоставить объяснительную?
3 дня

Председатель какой комиссии не входит в состав профсоюзного комитета по должности?
КРК

Назовите фамилию любого заместителя председателя Общероссийского Профсоюза образования
Елшина, Куприянова

Руководителем какой рабочей группы при Президиуме СКС Профсоюза является Виталий Антипин?
Рабочая группа при Президиуме СКС Профсоюза по вопросам студенческих общежитий

Как называется дисконтно-скидочная система Общероссийского Профсоюза образования?
ПрофПлюс

Когда празднуется день основания Общероссийского Профсоюза образования?
27 сентября

Не позднее скольких дней с даты принятия решения комиссии должен выйти приказ о переводе обучающегося с контракта на бюджет?
10 дней

Какой максимальный объем нагрузки студента в неделю в часах установлен Министерством науки РФ?
Не установлен

Какой орган является постоянно действующим представительным органом профсоюзных организаций студентов?
СКС

Какое животное изображено на гербе Томской области?
Лошадь

Напишите номер постановления Правительства РФ, которым утверждены правила оказания платных образовательных услуг
1441

Как называется нормативный правовой акт высшей юридической силы, который содержит первичные нормы права и принимается Российской Федерацией?
Федеральный закон

Сколько субъектов входит в состав Российской Федерации?
89

Какой документ определяет цели, задачи, порядок работы оргкомитета и регламент конкурсных испытаний конкурса на лучшее профбюро «Ты — лидер»?
Положение

По скольким критериям осуществляется оценка проектов Всероссийского конкурса молодежных проектов «Росмолодежь.Гранты»?
10

Напишите имя председателя СКС Профсоюза в Сибирском федеральном округе
Алексей

Напишите номер федерального закона о молодежной политике в Российской Федерации
489

Напишите домен сайта Общероссийского Профсоюза образования
eseur

Какой орган является высшим руководящим органом СКС Профсоюза?
Собрание

Как называют членов Профсоюза, выполняющих профсоюзную работу и не состоящих в трудовых отношениях с организацией Профсоюза?
Профактив

Перечислите существующие формы голосования, применяемые во время работы конференции
Открытая, закрытая

Целью какого национального проекта является становление и развитие патриотически настроенной и социально ответственной личности?
Молодежь и дети

Как называется выборный коллегиальный постоянно действующий руководящий орган первичной профсоюзной организации?
Профком (профсоюзный комитет)

Что является высшим органом ППО с численностью до 200 человек?
Собрание
`)

	blocks := strings.Split(raw, "\n\n")
	result := make([]directQuestion, 0, len(blocks))
	for _, block := range blocks {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		filtered := make([]string, 0, len(lines))
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			filtered = append(filtered, trimmed)
		}

		if len(filtered) < 2 {
			log.Printf("skip malformed direct question block: %q", block)
			continue
		}

		questionText := filtered[0]
		answerText := strings.Join(filtered[1:], " ")
		result = append(result, directQuestion{
			Text:   questionText,
			Answer: answerText,
		})
	}

	return result
}

func parseSingleQuizQuestion(raw string) (quizQuestion, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return quizQuestion{}, false
	}

	parts := strings.SplitN(text, "—", 2)
	if len(parts) != 2 {
		return quizQuestion{}, false
	}

	questionText := strings.TrimSpace(parts[0])
	if questionText == "" {
		return quizQuestion{}, false
	}

	answerPart := strings.TrimSpace(parts[1])
	if answerPart == "" {
		return quizQuestion{}, false
	}

	hint := ""
	openIdx := strings.Index(answerPart, "(")
	closeIdx := strings.LastIndex(answerPart, ")")
	if openIdx >= 0 && closeIdx > openIdx {
		hint = strings.TrimSpace(answerPart[openIdx+1 : closeIdx])
		answerPart = strings.TrimSpace(answerPart[:openIdx])
	}

	answerPart = strings.TrimSpace(answerPart)
	answerRaw := strings.ToLower(answerPart)
	var answer bool
	switch {
	case strings.HasPrefix(answerRaw, "да"):
		answer = true
		answerPart = strings.TrimSpace(answerPart[len("да"):])
	case strings.HasPrefix(answerRaw, "нет"):
		answer = false
		answerPart = strings.TrimSpace(answerPart[len("нет"):])
	default:
		return quizQuestion{}, false
	}

	// Keep everything after "да/нет" as hidden hint text.
	trailingHint := strings.TrimSpace(strings.TrimLeft(answerPart, ",.;:!-—"))
	if trailingHint != "" {
		if hint == "" {
			hint = trailingHint
		} else {
			hint = hint + ". " + trailingHint
		}
	}

	return quizQuestion{
		Text:   questionText,
		Hint:   hint,
		Answer: answer,
	}, true
}

func helpText() string {
	return "*Команды бота:*\n" +
		"• `/week` или \"События на ближайшую неделю\"\n" +
		"• `/month` или \"События на ближайший месяц\"\n" +
		"• `/compliment` или \"Комплимент профбюро\"\n" +
		"• `/question` или \"Вопрос-да/нет\" \\(квиз или открытый вопрос\\)\n" +
		"• `/about` или \"Обо мне\"\n" +
		"• `/team_status` или \"team status\"\n\n" +
		"_В групповых чатах используйте `/week`, `/month`, `/compliment`, `/question`, `/about` и `/team_status`\\._"
}

func commandKeyboard() tgbotapi.ReplyKeyboardMarkup {
	return tgbotapi.NewReplyKeyboard(
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("События на ближайшую неделю"),
		),
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("События на ближайший месяц"),
		),
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("Комплимент профбюро"),
		),
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("Вопрос-да/нет"),
		),
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("Обо мне"),
		),
		tgbotapi.NewKeyboardButtonRow(
			tgbotapi.NewKeyboardButton("team status"),
		),
	)
}

func formatPeriod(dateFrom, dateTo string) string {
	from := humanDate(dateFrom)
	to := humanDate(dateTo)
	return fmt.Sprintf("%s - %s", from, to)
}

func humanDate(raw string) string {
	parsed, err := time.Parse(dateLayout, strings.TrimSpace(raw))
	if err != nil {
		return raw
	}

	return parsed.Format("02.01.2006")
}

func escapeMarkdownV2(text string) string {
	replacer := strings.NewReplacer(
		`\\`, `\\\\`,
		`_`, `\_`,
		`*`, `\*`,
		`[`, `\[`,
		`]`, `\]`,
		`(`, `\(`,
		`)`, `\)`,
		`~`, `\~`,
		"`", "\\`",
		`>`, `\>`,
		`#`, `\#`,
		`+`, `\+`,
		`-`, `\-`,
		`=`, `\=`,
		`|`, `\|`,
		`{`, `\{`,
		`}`, `\}`,
		`.`, `\.`,
		`!`, `\!`,
	)

	return replacer.Replace(text)
}
