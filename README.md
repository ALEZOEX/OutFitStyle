# OutFitStyle

OutFitStyle подбирает одежду из гардероба пользователя с учётом погоды и предпочтений. Если ML-сервис недоступен, Go API может самостоятельно оценить вещи. Например, резервный алгоритм учитывает, насколько тёплой должна быть одежда в холодную погоду.

## Демо подбора в терминале

Что надеть, если утром было +26 °C, а к вечеру похолодало и пошёл дождь? [Консольный пример](server/cmd/outfit-demo/main.go) передаёт семь вымышленных вещей в тот же метод `FallbackRecommendationService.Rank`, который использует сервер. Для каждого прогноза он выводит первую вещь в трёх категориях.

Понадобится [Go 1.26.0 или новее](server/go.mod). При первом запуске Go загрузит зависимости. База данных, ключи API и ML-сервис для демо не нужны.

```bash
git clone https://github.com/ALEZOEX/OutFitStyle.git
cd OutFitStyle/server
go run ./cmd/outfit-demo
```

```text
+26 °C (Clear) · футболка · шорты · сандалии
+6 °C (Rain) · свитер · джинсы · ботинки
```

Допустим, ботинки промокли. Исключите их из подбора и сравните вторую строку.

```bash
go run ./cmd/outfit-demo -exclude ботинки
```

```text
+26 °C (Clear) · футболка · шорты · сандалии
+6 °C (Rain) · свитер · джинсы · кроссовки
```

## Как устроен подбор

1. [Клиент Flutter](client/) использует Riverpod для управления состоянием. Зависимости перечислены в [pubspec.yaml](client/pubspec.yaml).
2. В [RecommendationService.Create](server/internal/core/application/services/recommendation_service.go) можно проследить, как Go API обрабатывает запрос на подбор. Метод `Regenerate` отвечает за повторный подбор.
3. [Python-сервис на FastAPI](ml-service/api/main.py) принимает запросы на ранжирование по пути `POST /api/v1/rank`. Проверки состояния доступны по `GET /health` и `GET /ready`.
4. Если ранжирование через ML завершается ошибкой, метод `rankLiteOrFallback` обращается к [резервному алгоритму](server/internal/core/application/services/fallback_recommendation_service.go). В [тестах](server/internal/core/application/services/fallback_recommendation_service_test.go) есть примеры для дождя и холода, а также проверка исключённых вещей.

## Тесты

Из каталога `server` запустите проверки резервного подбора.

```bash
go test ./internal/core/application/services -run '^TestFallbackRecommendationService_' -v
```

Каждую из следующих команд выполняйте из корня репозитория.

- Go API — `cd server && go test ./...`.
- Python — в окружении с установленными [зависимостями сервиса](ml-service/requirements.txt) и [тестов](ml-service/requirements-dev.txt) выполните `cd ml-service && pytest tests/`.
- Flutter — `cd client && flutter pub get && flutter test`. Для запуска клиента на подключённом устройстве выполните `flutter run` из каталога `client`.

## Сервисы и окружение

Точка входа Go API находится в [server/cmd/server](server/cmd/server/). Для запуска ML-сервиса см. [Dockerfile](ml-service/Dockerfile). Состав окружения описан в [docker-compose.yml](docker-compose.yml). Для локальной настройки скопируйте `.env.example` в новый файл `.env` и заполните параметры используемых сервисов.

Дополнительные материалы доступны в [документации](docs/), [конфигурациях инфраструктуры](infrastructure/) и [манифестах Kubernetes](k8s/).
