// Russian labels and help for the settings fields, by setting name. The hub catalog's Doc
// (internal/settings) stays English, for the CLI and the docs; the UI speaks in its own
// words and shows the variable name in small text next to it. No entry: the label from the name, the help from Doc.

export interface SettingText {
  label: string;
  help?: string;
}

export const SETTING_TEXT: Record<string, SettingText> = {
  // Home Assistant and MQTT
  HASS_URL: { label: "Адрес Home Assistant", help: "Например http://ha.local:8123." },
  HASS_TOKEN: { label: "Долгоживущий токен", help: "Профиль пользователя HA → Безопасность → Долгоживущие токены. Без токена умный дом выключен." },
  MQTT_BROKER: { label: "MQTT-брокер", help: "tcp://host:1883. Пусто — без MQTT." },
  MQTT_USERNAME: { label: "Пользователь MQTT" },
  MQTT_PASSWORD: { label: "Пароль MQTT" },
  CHESHIRE_HA_AUTOMATIONS: { label: "Автоматизации голосом", help: "Ассистент создаёт и удаляет свои автоматизации и скрипты Home Assistant после «да». Нужен токен администратора HA. Действует сразу." },

  // Spotify and Soloist
  SPOTIFY_CLIENT_ID: { label: "Client ID приложения", help: "Из Spotify Developer Dashboard." },
  SPOTIFY_CLIENT_SECRET: { label: "Client secret приложения" },
  SOLOIST_API_KEY: { label: "Ключ Soloist", help: "Ключ аккаунта Premium: Soloist проигрывает музыку на колонках." },

  // GitHub: problem reports
  CHESHIRE_GITHUB_TOKEN: { label: "Токен GitHub", help: "Issues: Read and write на репозиторий задач. Пусто — жалобы не принимаются." },
  CHESHIRE_ISSUES_REPO: { label: "Репозиторий задач", help: "owner/name. По умолчанию — сам проект Cheshire." },
  CHESHIRE_ISSUES_LABELS: { label: "Метки", help: "Через запятую." },
  CHESHIRE_ISSUES_REVIEW: { label: "Сначала проверка", help: "Да — жалоба ждёт администратора на странице «Жалобы»; нет — уходит на GitHub сразу." },

  // Model
  LLM_PROVIDER: { label: "Провайдер", help: "anthropic — Claude; openai — любой OpenAI-совместимый Chat Completions. Пусто — по заданным ключам." },
  LLM_API_KEY: { label: "Ключ API", help: "Для своего сервера в домашней сети (Ollama, vLLM) может не понадобиться." },
  LLM_MODEL: { label: "Модель", help: "Пусто — claude-haiku-5-5 у anthropic; для openai имя модели обязательно." },
  LLM_EFFORT: { label: "Глубина рассуждений", help: "Только у моделей Claude: low отвечает быстрее всего." },
  LLM_BASE_URL: { label: "Адрес API", help: "OpenAI-совместимый …/v1 (Ollama http://host:11434/v1, vLLM) или прокси Anthropic. Пусто — адрес провайдера." },
  ANTHROPIC_API_KEY: { label: "Ключ Anthropic (прежнее имя)" },
  CLAUDE_MODEL: { label: "Модель Claude (прежнее имя)" },
  NEBIUS_API_KEY: { label: "Ключ OpenAI-совместимого API (прежнее имя)" },
  MODEL: { label: "Модель Chat Completions (прежнее имя)" },
  TOKENFACTORY_BASE_URL: { label: "Адрес Chat Completions (прежнее имя)" },
  ALICE_CONVERSATION_IDLE: { label: "Тишина, после которой разговор начинается заново", help: "Длительность: 10m, 30s." },

  // Recognition
  STT_URL: { label: "Адрес API", help: "…/v1 OpenAI-совместимого /audio/transcriptions, который принимает Ogg/Opus: speaches, faster-whisper-server, OpenAI." },
  STT_MODEL: { label: "Модель", help: "whisper-1 для OpenAI." },
  STT_API_KEY: { label: "Ключ API", help: "Пусто — без ключа." },
  STT_LANGUAGE: { label: "Язык", help: "Код ISO 639-1 (ru); auto — сервер определит сам." },
  STT_PROMPT: { label: "Подсказка распознаванию", help: "Пусто — встроенный словарь команд по-русски; off — без подсказки." },

  // Synthesis
  TTS_PROVIDER: { label: "Протокол", help: "stream — поток по WebSocket; openai — POST /audio/speech. Пусто — по адресу." },
  TTS_URL: { label: "Адрес", help: "ws(s)://…/v1/audio/speech/stream для stream, …/v1 для openai." },
  TTS_VOICE: { label: "Голос", help: "Пусто — голос сервера по умолчанию (alloy у openai)." },
  TTS_MODEL: { label: "Модель", help: "Пусто — tts-1 у openai, выбор сервера у stream." },
  TTS_API_KEY: { label: "Ключ API", help: "Пусто — без ключа." },
  TTS_SAMPLE_RATE: { label: "Частота ответа сервера, Гц", help: "Всё, кроме 24000, хаб пересчитывает." },
  TTS_LANGUAGE: { label: "Язык (stream)", help: "Поле language протокола stream; у openai его нет." },

  // Web search
  TAVILY_API_KEY: { label: "Ключ Tavily", help: "Без ключа веб-поиск выключен." },
  TAVILY_SEARCH_DEPTH: { label: "Глубина поиска", help: "fast, basic или advanced: глубже — дольше и дороже." },
  ALICE_MAX_SEARCHES: { label: "Поисков за ход" },

  // Home
  WEATHER_CITY: { label: "Город", help: "Его называет промпт агента; о нём вопросы о погоде без города. Пусто — агент переспросит." },
  HOME_TIMEZONE: { label: "Часовой пояс", help: "IANA, например Europe/Berlin. Пусто — пояс процесса хаба." },

  // Stations
  CHESHIRE_STATIONS: { label: "Реестр станций из окружения", help: "Если задан, он главнее реестра выше и правится только в деплое." },
  UPDATE_MANIFEST_URL: { label: "Манифест обновлений", help: "Адрес подписанного манифеста прошивки. Пусто — обновления выключены." },

  // Voice
  CHESHIRE_VOICE_THRESHOLD: { label: "Порог узнавания голоса", help: "Косинусная близость, (0, 1]: выше — строже." },
  CHESHIRE_VOICE_MARGIN: { label: "Отрыв от второго профиля", help: "[0, 1): насколько лучший профиль должен обгонять следующий." },
  CHESHIRE_CHILD_SCORE: { label: "Уверенность «это ребёнок»", help: "С какой уверенностью классификатора возраста незнакомый голос получает детский режим." },
  CHESHIRE_CHILD_BY_VOICE: { label: "Детский режим по голосу", help: "false — только по флагу «ребёнок» в профиле." },

  // Behaviour
  CHESHIRE_HUB_VAD_RATIO: { label: "Речь громче шума в", help: "Конец фразы: во сколько раз энергия кадра выше шума, чтобы считаться речью." },
  CHESHIRE_HUB_VAD_MIN: { label: "Минимальная энергия речи" },
  CHESHIRE_HUB_VOICE_SHARE: { label: "Доля громкости слова активации", help: "Что ещё считается речью, от громкости слова активации." },
  CHESHIRE_HUB_END_SILENCE_MS: { label: "Тишина, закрывающая фразу, мс" },
  CHESHIRE_HUB_SPEECH_RUN_MS: { label: "Непрерывная речь, которая считается, мс" },
  CHESHIRE_DND_VOLUME: { label: "Громкость в «не беспокоить»", help: "Потолок громкости, 0–100." },
  CHESHIRE_DND_SCHEDULE: { label: "Расписание «не беспокоить»", help: "По комнате, имени или id станции: bedroom=23:00-07:00;…" },
  CHESHIRE_SELFTEST_INTERVAL: { label: "Период самопроверки", help: "Синтез → распознавание по кругу; 0 — выключена." },

  // Built-in MCP servers
  CHESHIRE_MCP_CALC: { label: "Калькулятор", help: "Арифметика, единицы, сколько осталось до даты." },
  CHESHIRE_MCP_SERVERS: { label: "Внешние MCP-серверы из окружения", help: "JSON-массив записей (docs/mcp.md); только деплой." },
  CHESHIRE_MCP_UI_STDIO: { label: "stdio-серверы из UI", help: "Это команды на машине хаба, поэтому включается только в деплое." },

  // Login
  CHESHIRE_AUTH: { label: "Вход в UI", help: "required — по паролю или OIDC; off — для доверенной сети: каждый, кто дошёл до порта, администратор." },
  CHESHIRE_ADMIN_USER: { label: "Первый администратор", help: "Заводится при старте, если пользователей ещё нет и вход по паролю включён." },
  CHESHIRE_ADMIN_PASSWORD: { label: "Пароль первого администратора" },
  CHESHIRE_PASSWORD_LOGIN: { label: "Аварийный вход по паролю", help: "С OIDC вход только через провайдера; true возвращает пароль и setup-токен. Без OIDC пароль есть всегда." },
  CHESHIRE_TRUSTED_PROXIES: { label: "Доверенные прокси", help: "Адреса или CIDR через запятую: их X-Forwarded-For учитывается в лимите попыток входа." },
  CHESHIRE_PUBLIC_URL: { label: "Публичный адрес хаба", help: "Redirect URI для OIDC — этот адрес + /auth/oidc/callback, для Spotify — + /spotify/callback." },
  OIDC_ISSUER: { label: "Издатель OIDC", help: "Адрес issuer (discovery). Пусто — вход через OIDC выключен." },
  OIDC_CLIENT_ID: { label: "Client ID" },
  OIDC_CLIENT_SECRET: { label: "Client secret" },
  OIDC_SCOPES: { label: "Scopes", help: "Через пробел." },
  OIDC_ROLES_CLAIM: { label: "Где роли в токене", help: "Путь через точку, например realm_access.roles у Keycloak." },
  OIDC_ADMIN_ROLE: { label: "Роль администратора" },
  OIDC_MEMBER_ROLE: { label: "Роль участника" },

  // Observability
  CLICKHOUSE_URL: { label: "Адрес ClickHouse", help: "HTTP-адрес, откуда UI читает журнал ходов. Пусто — журнал в памяти." },
  CLICKHOUSE_USER: { label: "Пользователь ClickHouse", help: "Нужен SELECT на таблицу ходов." },
  CLICKHOUSE_PASSWORD: { label: "Пароль ClickHouse" },

  // Startup
  LISTEN_ADDR: { label: "Адрес хаба", help: "Потоки станций, веб-интерфейс и /metrics." },
  CHESHIRE_LOG_LEVEL: { label: "Уровень лога" },
  CHESHIRE_HUB_VERSION: { label: "Версия хаба", help: "Заменяет версию, вшитую в бинарь." },
  CHESHIRE_DATA_DIR: { label: "Каталог данных", help: "База SQLite и созданный ключ шифрования." },
  CHESHIRE_DATABASE_URL: { label: "База данных", help: "sqlite:///путь.db или postgres://…; пусто — SQLite в каталоге данных." },
  CHESHIRE_SECRET_KEY: { label: "Ключ шифрования секретов" },
  CHESHIRE_PHRASE_DIR: { label: "Кэш фраз", help: "Готовые фразы на случай, когда синтез лежит." },
  CHESHIRE_VOICE_DIR: { label: "Прежние профили голосов", help: "JSON-файлы; в базу переносятся один раз." },
  SPOTIFY_DATA_DIR: { label: "Каталог Spotify" },
  OTEL_EXPORTER_OTLP_ENDPOINT: { label: "OTLP: трейсы и журнал ходов" },
  OTEL_EXPORTER_OTLP_TRACES_ENDPOINT: { label: "OTLP: только трейсы" },
  OTEL_EXPORTER_OTLP_LOGS_ENDPOINT: { label: "OTLP: только журнал ходов" },
  OTEL_EXPORTER_OTLP_PROTOCOL: { label: "Протокол OTLP" },
  OTEL_SERVICE_NAME: { label: "service.name" },
};

/** The field's label: its own, or the setting name. */
export function settingLabel(name: string): string {
  return SETTING_TEXT[name]?.label ?? name;
}

/** The help: its own in Russian; otherwise the hub's Doc, so the field is not left unexplained. */
export function settingHelp(name: string, doc?: string): string | undefined {
  return SETTING_TEXT[name]?.help ?? (SETTING_TEXT[name] ? undefined : doc);
}

/** The groups of the Settings page: order, label and one line about what is inside. */
export const SETTINGS_GROUPS: { id: string; title: string; hint: string }[] = [
  { id: "home", title: "Дом", hint: "Город и часовой пояс: промпт агента, время будильников." },
  { id: "stations", title: "Станции", hint: "Реестр колонок и их токены, обновления прошивки." },
  { id: "voice", title: "Голос", hint: "Узнавание людей по голосу и детский режим." },
  { id: "behaviour", title: "Поведение", hint: "Конец фразы, «не беспокоить», самопроверка синтеза и распознавания." },
  { id: "integrations", title: "Встроенные MCP-серверы", hint: "Какие встроенные инструменты включены; погода, курсы и прочее — внешние серверы на странице «Интеграции»." },
  { id: "auth", title: "Вход", hint: "Вход в веб-интерфейс и OIDC-провайдер." },
  { id: "observability", title: "Наблюдаемость", hint: "Журнал ходов в ClickHouse." },
  { id: "bootstrap", title: "Запуск", hint: "Только окружение деплоя: адрес, база, ключ шифрования, логи, OTLP." },
];

export function settingsGroupTitle(id: string): string {
  return SETTINGS_GROUPS.find((g) => g.id === id)?.title ?? id;
}
