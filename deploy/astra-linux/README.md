# Развёртывание MES_Pharma на Astra Linux Special Edition

Документ описывает порядок офлайн-сборки и развёртывания платформы в закрытом контуре предприятия с включённой замкнутой программной средой (ЗПС).

## 1. Предварительные условия

- Astra Linux Special Edition актуального обновления, режим ЗПС включён.
- Установлены Docker или Podman из репозитория Astra Linux / внутренних зеркал.
- Доступ к внутреннему Artifact Registry (Harbor / Nexus) с зеркалами Go-модулей, npm-пакетов и базовых образов.
- Корпоративный PKI (Vault PKI / step-ca) для выпуска mTLS-сертификатов.
- Синхронизация времени с NTP-сервером предприятия (NTS / симметричная аутентификация).

## 2. Офлайн-сборка

```bash
export GOPROXY=https://nexus.CHANGE_ME/repository/go-proxy
export GOSUMDB=off
export npm_config_registry=https://nexus.CHANGE_ME/repository/npm-proxy

make build          # статические исполняемые файлы в bin/
make ui-install && make ui-build
```

Образы собираются из базовых образов внутреннего реестра:

```bash
docker build --build-arg GO_BASE=harbor.CHANGE_ME/base/golang:1.23 \
  --build-arg RUNTIME_BASE=harbor.CHANGE_ME/base/distroless-static:nonroot \
  -f deploy/docker/Dockerfile.go-service --build-arg CMD_PATH=./cmd/mes-core services/mes-core
```

## 3. Подписание в условиях ЗПС

Исполняемые файлы и пакеты подписываются электронной подписью для механизма ЗПС Astra Linux SE в соответствии с эксплуатационной документацией ОС. Образы контейнеров подписываются Cosign локальным ключом; в TEST и PROD допускается развёртывание только образов с валидной подписью.

## 4. Мандатный контроль и учётные записи

- Службы запускаются от непривилегированных учётных записей.
- Каталоги данных и журналов получают минимально необходимые права доступа.
- Файлы ключей и сертификатов доступны только владельцу службы (права 0400/0600).

## 5. Особенности среды PROD

- Эмуляторы оборудования (`device-simulators`) не входят в состав поставки PROD; запуск при `MES_ENV=prod` блокируется программно.
- Конфигурация формируется по шаблону `deploy/environments/prod/config.example.yaml` (HAProxy + Keepalived, Patroni x3, etcd x3, Vault).
- Открытый порт печати 9100/TCP не используется; печать выполняется по TLS (9143/TCP) или IPPS (631/TCP).
