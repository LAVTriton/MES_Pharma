# Матрица трассируемости требований (URS -> FS -> Тесты)

Матрица поддерживается в актуальном состоянии при каждом изменении GMP-функций (Validation-as-Code). Идентификаторы тестов указываются в именах или комментариях автотестов.

| URS | Описание | FS | Реализация (модуль) | Автотест / протокол | Квалификация | Статус |
|---|---|---|---|---|---|---|
| URS-DI-001 | Неизменяемый Audit Trail, хеш-цепочка SHA-256, подпись и внешнее якорение | FS-AUD-001 | services/mes-core/internal/audit, services/mes-core/internal/crypto, migrations/000001, 000002 | TestOQ01_AuditChainIntegrityAndSequentiality, TestOQ02_AuditChainTamperDetection, TestOQ01_OQ04_EndToEndSecurityFlow (OQ-01, OQ-02) | OQ | Реализовано (Этап 1) |
| URS-SEC-001 | Доменная аутентификация OIDC/AD, матрица RBAC, запрет DEV-провайдера в PROD | FS-AUTH-001 | services/mes-core/internal/auth, services/mes-core/internal/httpapi | TestOQ03_DevProviderForbiddenInProd, TestOQ03_OIDCValidationAndRBAC, TestOQ03_DevEndpointsDisabledInProd (OQ-03) | OQ | Реализовано (Этап 1) |
| URS-ES-001 | Электронная подпись 21 CFR Part 11, повторная аутентификация и правило «четыре глаза» | FS-ES-001 | services/mes-core/internal/esign, services/mes-core/migrations/000002_security_and_esignatures.sql | TestOQ04_ReAuthAndMandatoryAttributes, TestOQ04_FourEyesRuleAndAuditLogging, TestOQ01_OQ04_EndToEndSecurityFlow (OQ-04) | OQ | Реализовано (Этап 1) |
| URS-WD-001 | Валидация штрих-кодов GS1 | FS-SCN-001 | services/device-gateway/internal/scanners/gs1.go | gs1_test.go, OQ-05 | OQ | Реализовано (модульный тест) |
| URS-WD-002 | Приём стабильного веса | FS-WD-001 | services/device-gateway/internal/scales | OQ-06 | OQ | Каркас (Этап 0) |
| URS-WD-003 | Fail-Closed при потере связи | FS-WD-002 | services/device-gateway | OQ-07 | OQ | Запланировано (Этап 3) |
| URS-LBL-001 | Защищённая печать этикеток | FS-LBL-001 | services/device-gateway/internal/printers | OQ-08 | OQ | Каркас (Этап 0) |
| URS-ENV-001 | Запрет эмуляторов в PROD | FS-SIM-001 | services/device-simulators/cmd/simulators | main_test.go, OQ-10 | IQ/OQ | Реализовано |
