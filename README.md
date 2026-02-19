# HITs Head Of Student Union Bot

Telegram-бот на Go, который получает события из `https://studprofcom.tsu.ru/api/v1/jsonrpc`.

Поддерживаемые команды:
- `События на ближайшую неделю` (или `/week`)
- `События на ближайший месяц` (или `/month`)

## Запуск в Docker Compose

1. Скопируйте пример env:
   - `cp .env.example .env`
2. Укажите токен Telegram-бота в `.env`:
   - `TELEGRAM_BOT_TOKEN=...`
3. Запустите:
   - `docker compose up -d --build`

## Локальный запуск

1. Установите переменные окружения:
   - `export TELEGRAM_BOT_TOKEN=...`
   - `export EVENTS_RPC_URL=https://studprofcom.tsu.ru/api/v1/jsonrpc` (опционально)
2. Выполните:
   - `go run ./main.go`
