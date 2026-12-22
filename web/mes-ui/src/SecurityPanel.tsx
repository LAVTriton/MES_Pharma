import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  AuditRecord,
  AuditVerifyReport,
  DevAccount,
  Principal,
  SignatureMeaning,
  SignatureRecord,
  createCosignature,
  createSignature,
  fetchAuditRecords,
  fetchDevAccounts,
  fetchSignatures,
  issueDevSession,
  verifyAuditChain,
} from "./api";

interface SecurityPanelProps {
  initialJwt?: string;
  initialPrincipal?: Principal | null;
  onSessionChange?: (jwt: string, principal: Principal) => void;
}

export default function SecurityPanel({ initialJwt = "", initialPrincipal = null, onSessionChange }: SecurityPanelProps) {
  const [accounts, setAccounts] = useState<DevAccount[]>([]);
  const [selectedLogin, setSelectedLogin] = useState<string>("");
  const [sessionJwt, setSessionJwt] = useState<string>(initialJwt);
  const [principal, setPrincipal] = useState<Principal | null>(initialPrincipal);

  const [auditItems, setAuditItems] = useState<AuditRecord[]>([]);
  const [auditTotal, setAuditTotal] = useState<number>(0);
  const [verifyReport, setVerifyReport] = useState<AuditVerifyReport | null>(null);
  const [filterEntity, setFilterEntity] = useState<string>("");
  const [filterActor, setFilterActor] = useState<string>("");
  const [filterAction, setFilterAction] = useState<string>("");

  const [signatures, setSignatures] = useState<SignatureRecord[]>([]);
  const [entityType, setEntityType] = useState<string>("weigh_step");
  const [entityId, setEntityId] = useState<string>("WD-2026-001");
  const [meaning, setMeaning] = useState<SignatureMeaning>("PERFORMED_BY");
  const [reason, setReason] = useState<string>("Завершение навески активной фармацевтической субстанции");
  const [payloadText, setPayloadText] = useState<string>("batch=B2026-01;material=API-01;net_kg=12.500");
  const [reauthConfirmed, setReauthConfirmed] = useState<boolean>(true);
  const [cosignReason, setCosignReason] = useState<string>("Независимая проверка веса и идентификации тары");

  const [statusMessage, setStatusMessage] = useState<string>("");
  const [errorMessage, setErrorMessage] = useState<string>("");

  const refreshData = useCallback(
    async (jwt: string) => {
      if (!jwt) return;
      try {
        const [auditRes, sigRes] = await Promise.all([
          fetchAuditRecords(jwt, {
            entityType: filterEntity.trim() || undefined,
            actorId: filterActor.trim() || undefined,
            action: filterAction.trim() || undefined,
          }),
          fetchSignatures(jwt),
        ]);
        setAuditItems(auditRes.items ?? []);
        setAuditTotal(auditRes.total ?? 0);
        setSignatures(sigRes ?? []);
      } catch (err) {
        setErrorMessage(err instanceof Error ? err.message : "Ошибка загрузки данных безопасности");
      }
    },
    [filterEntity, filterActor, filterAction],
  );

  const switchAccount = useCallback(
    async (login: string) => {
      setErrorMessage("");
      setStatusMessage("");
      setVerifyReport(null);
      try {
        const session = await issueDevSession(login, true);
        setSelectedLogin(login);
        setSessionJwt(session.access_jwt);
        setPrincipal(session.principal);
        onSessionChange?.(session.access_jwt, session.principal);
        setStatusMessage("Активирована DEV-сессия: " + session.principal.full_name + " (" + session.principal.roles.join(", ") + ")");
        await refreshData(session.access_jwt);
      } catch (err) {
        setErrorMessage(err instanceof Error ? err.message : "Ошибка переключения учётной записи");
      }
    },
    [refreshData],
  );

  useEffect(() => {
    fetchDevAccounts()
      .then((list) => {
        setAccounts(list);
        if (list.length > 0) {
          void switchAccount(list[0].login);
        }
      })
      .catch((err) => {
        setErrorMessage(err instanceof Error ? err.message : "Не удалось загрузить список DEV-учётных записей");
      });
  }, [switchAccount]);

  async function handleSignSubmit(e: FormEvent) {
    e.preventDefault();
    if (!sessionJwt) return;
    setErrorMessage("");
    setStatusMessage("");
    try {
      const rec = await createSignature(sessionJwt, {
        entity_type: entityType,
        entity_id: entityId,
        meaning,
        reason,
        payload: payloadText,
        reauth_confirmed: reauthConfirmed,
      });
      setStatusMessage("Электронная подпись зарегистрирована: ID=" + rec.id + ", запись аудита seq=" + rec.audit_record_id);
      await refreshData(sessionJwt);
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : "Ошибка электронной подписи");
      await refreshData(sessionJwt);
    }
  }

  async function handleCosign(parentId: string) {
    if (!sessionJwt) return;
    setErrorMessage("");
    setStatusMessage("");
    try {
      const rec = await createCosignature(sessionJwt, {
        parent_signature_id: parentId,
        meaning: "VERIFIED_BY",
        reason: cosignReason,
        reauth_confirmed: reauthConfirmed,
      });
      setStatusMessage("Второе подписание («четыре глаза») выполнено: ID=" + rec.id + ", аудит seq=" + rec.audit_record_id);
      await refreshData(sessionJwt);
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : "Отказ второго подписания");
      await refreshData(sessionJwt);
    }
  }

  async function handleVerifyChain() {
    if (!sessionJwt) return;
    setErrorMessage("");
    setStatusMessage("");
    try {
      const report = await verifyAuditChain(sessionJwt);
      setVerifyReport(report);
    } catch (err) {
      setErrorMessage(err instanceof Error ? err.message : "Ошибка проверки целостности цепочки");
    }
  }

  return (
    <div className="security-stack">
      <section className="card">
        <h3>Доменная сессия и RBAC (DEV-провайдер)</h3>
        <div className="row-wrap">
          <label className="field-inline">
            <span>Учётная запись:</span>
            <select
              value={selectedLogin}
              onChange={(e) => {
                void switchAccount(e.target.value);
              }}
            >
              {accounts.map((a) => (
                <option key={a.login} value={a.login}>
                  {a.full_name} ({a.login} — {a.roles.join(", ")})
                </option>
              ))}
            </select>
          </label>
          <button
            type="button"
            className="btn-secondary"
            onClick={() => {
              if (selectedLogin) void switchAccount(selectedLogin);
            }}
          >
            Обновить auth_time (prompt=login)
          </button>
        </div>
        {principal && (
          <div className="principal-meta">
            <span>
              <strong>Сотрудник:</strong> {principal.full_name} ({principal.login})
            </span>
            <span>
              <strong>Роли:</strong> {principal.roles.join(", ")}
            </span>
            <span>
              <strong>Разрешения:</strong> {principal.permissions.join(", ")}
            </span>
          </div>
        )}
      </section>

      {statusMessage && <div className="alert alert-ok">{statusMessage}</div>}
      {errorMessage && <div className="alert alert-err">{errorMessage}</div>}

      <section className="card">
        <h3>Электронная подпись (FDA 21 CFR Part 11) и правило «четыре глаза»</h3>
        <form className="form-grid" onSubmit={(e) => void handleSignSubmit(e)}>
          <label>
            <span>Тип объекта</span>
            <input value={entityType} onChange={(e) => setEntityType(e.target.value)} required />
          </label>
          <label>
            <span>Идентификатор объекта</span>
            <input value={entityId} onChange={(e) => setEntityId(e.target.value)} required />
          </label>
          <label>
            <span>Значение подписи (Meaning)</span>
            <select value={meaning} onChange={(e) => setMeaning(e.target.value as SignatureMeaning)}>
              <option value="PERFORMED_BY">PERFORMED_BY (Выполнил)</option>
              <option value="VERIFIED_BY">VERIFIED_BY (Проверил)</option>
              <option value="APPROVED_BY">APPROVED_BY (Утвердил)</option>
              <option value="RELEASED_BY">RELEASED_BY (Выпустил серию)</option>
            </select>
          </label>
          <label>
            <span>Причина подписания</span>
            <input value={reason} onChange={(e) => setReason(e.target.value)} required />
          </label>
          <label className="span-2">
            <span>Подписываемые данные (вычисляется SHA-256)</span>
            <input value={payloadText} onChange={(e) => setPayloadText(e.target.value)} required />
          </label>
          <label className="checkbox-row span-2">
            <input
              type="checkbox"
              checked={reauthConfirmed}
              onChange={(e) => setReauthConfirmed(e.target.checked)}
            />
            <span>Подтверждаю повторную аутентификацию подписанта (окно свежести auth_time ≤ 120 с)</span>
          </label>
          <div className="span-2">
            <button type="submit" className="btn-primary">
              Подписать запись (21 CFR Part 11)
            </button>
          </div>
        </form>

        <div className="cosign-bar">
          <label className="field-inline">
            <span>Причина второго подписания:</span>
            <input value={cosignReason} onChange={(e) => setCosignReason(e.target.value)} />
          </label>
        </div>

        <table className="data-table">
          <thead>
            <tr>
              <th>Подписант (роль)</th>
              <th>Значение</th>
              <th>Объект</th>
              <th>Время (UTC)</th>
              <th>Связь / действие</th>
            </tr>
          </thead>
          <tbody>
            {signatures.length === 0 ? (
              <tr>
                <td colSpan={5} className="muted">
                  Электронные подписи пока не зарегистрированы.
                </td>
              </tr>
            ) : (
              signatures.map((s) => (
                <tr key={s.id}>
                  <td>
                    {s.signer_full_name} ({s.signer_role})
                  </td>
                  <td>
                    <code>{s.meaning}</code>
                  </td>
                  <td>
                    {s.entity_type}/{s.entity_id}
                  </td>
                  <td>{s.signed_at_utc}</td>
                  <td>
                    {s.parent_signature_id ? (
                      <span className="badge-ok">Вторая подпись (4 глаза)</span>
                    ) : (
                      <button
                        type="button"
                        className="btn-secondary"
                        onClick={() => void handleCosign(s.id)}
                      >
                        Подписать вторым лицом (4 глаза)
                      </button>
                    )}
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </section>

      <section className="card">
        <div className="section-head">
          <h3>Неизменяемый журнал аудита (Audit Trail, записей: {auditTotal})</h3>
          <div className="row-wrap">
            <button type="button" className="btn-secondary" onClick={() => void refreshData(sessionJwt)}>
              Обновить журнал
            </button>
            <button type="button" className="btn-primary" onClick={() => void handleVerifyChain()}>
              Проверить целостность цепочки
            </button>
          </div>
        </div>

        {verifyReport && (
          <div className={verifyReport.valid ? "alert alert-ok" : "alert alert-err"}>
            {verifyReport.valid ? (
              <>
                Целостность цепочки подтверждена: проверено записей — <strong>{verifyReport.checked_records}</strong>,
                текущий хеш — <code>{verifyReport.head_hash.slice(0, 16)}…</code>
              </>
            ) : (
              <>
                Обнаружено нарушение целостности на записи <strong>seq={verifyReport.first_corrupted_seq}</strong>:{" "}
                {verifyReport.failure_reason}
              </>
            )}
          </div>
        )}

        <div className="filter-row">
          <input
            placeholder="Фильтр entity_type"
            value={filterEntity}
            onChange={(e) => setFilterEntity(e.target.value)}
          />
          <input
            placeholder="Фильтр actor_id / логин"
            value={filterActor}
            onChange={(e) => setFilterActor(e.target.value)}
          />
          <input
            placeholder="Фильтр action"
            value={filterAction}
            onChange={(e) => setFilterAction(e.target.value)}
          />
        </div>

        <table className="data-table">
          <thead>
            <tr>
              <th>Seq</th>
              <th>Время (UTC)</th>
              <th>Субъект (роль)</th>
              <th>Событие</th>
              <th>Объект</th>
              <th>Причина</th>
              <th>SHA-256 / ключ</th>
            </tr>
          </thead>
          <tbody>
            {auditItems.length === 0 ? (
              <tr>
                <td colSpan={7} className="muted">
                  Записи журнала аудита отсутствуют.
                </td>
              </tr>
            ) : (
              auditItems.map((rec) => (
                <tr key={rec.seq}>
                  <td>{rec.seq}</td>
                  <td>{rec.occurred_at}</td>
                  <td>
                    {rec.actor_login} ({rec.actor_role})
                  </td>
                  <td>
                    <code>{rec.action}</code>
                  </td>
                  <td>
                    {rec.entity_type}/{rec.entity_id}
                  </td>
                  <td>{rec.reason ?? "—"}</td>
                  <td>
                    <code>{rec.record_hash.slice(0, 12)}…</code> ({rec.key_version})
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </section>
    </div>
  );
}

