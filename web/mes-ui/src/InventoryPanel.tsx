import { FormEvent, useCallback, useEffect, useState } from "react";
import { Principal } from "./api";
import {
  FEFOResult,
  GenealogyReport,
  HandlingUnit,
  MaterialLot,
  allocateFEFO,
  changeLotQualityStatus,
  fetchGenealogy,
  fetchHandlingUnits,
  fetchLots,
} from "./stage2Api";

interface Props {
  sessionJwt: string;
  principal: Principal | null;
}

export default function InventoryPanel({ sessionJwt, principal }: Props) {
  const [lots, setLots] = useState<MaterialLot[]>([]);
  const [hus, setHus] = useState<HandlingUnit[]>([]);
  const [materialCode, setMaterialCode] = useState<string>("API-PAR-01");
  const [requiredMg, setRequiredMg] = useState<string>("30000000");
  const [fefo, setFefo] = useState<FEFOResult | null>(null);

  const [qaLotId, setQaLotId] = useState<string>("");
  const [qaStatus, setQaStatus] = useState<"APPROVED" | "REJECTED" | "QUARANTINE">("APPROVED");
  const [qaReason, setQaReason] = useState<string>("Положительное заключение входного контроля ОКК");
  const [reauthConfirmed, setReauthConfirmed] = useState<boolean>(true);

  const [genealogyBatch, setGenealogyBatch] = useState<string>("");
  const [genealogyLotId, setGenealogyLotId] = useState<string>("");
  const [genealogy, setGenealogy] = useState<GenealogyReport | null>(null);

  const [statusMsg, setStatusMsg] = useState<string>("");
  const [error, setError] = useState<string>("");

  const load = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [lotList, huList] = await Promise.all([fetchLots(sessionJwt), fetchHandlingUnits(sessionJwt)]);
      setLots(lotList);
      setHus(huList);
      if (lotList.length > 0 && !qaLotId) {
        setQaLotId(lotList[0].id);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки данных сырья");
    }
  }, [sessionJwt, qaLotId]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleFEFO(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt) return;
    setError("");
    try {
      const res = await allocateFEFO(sessionJwt, materialCode.trim(), Number(requiredMg));
      setFefo(res);
    } catch (e) {
      setFefo(null);
      setError(e instanceof Error ? e.message : "Ошибка подбора по FEFO");
    }
  }

  async function handleQAStatus(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt || !qaLotId) return;
    setError("");
    setStatusMsg("");
    try {
      const updated = await changeLotQualityStatus(sessionJwt, qaLotId, {
        status: qaStatus,
        reason: qaReason.trim(),
        reauth_confirmed: reauthConfirmed,
      });
      setStatusMsg("Статус партии " + updated.internal_lot + " изменён на " + updated.quality_status);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка перевода статуса качества");
    }
  }

  async function handleGenealogy(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt) return;
    setError("");
    try {
      const rep = await fetchGenealogy(sessionJwt, {
        batchNumber: genealogyBatch.trim() || undefined,
        lotId: genealogyLotId.trim() || undefined,
      });
      setGenealogy(rep);
    } catch (e) {
      setGenealogy(null);
      setError(e instanceof Error ? e.message : "Ошибка запроса прослеживаемости");
    }
  }

  if (!sessionJwt) {
    return <p className="note">Для работы с модулем «Движение сырья» выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  const isQA = principal?.roles.includes("qa") ?? false;

  return (
    <div className="panel-grid">
      {error && <div className="alert alert-error">{error}</div>}
      {statusMsg && <div className="alert alert-ok">{statusMsg}</div>}

      <section className="card">
        <h3>Партии сырья и сертификаты анализа (CoA)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Внутренняя партия</th>
                <th>Материал</th>
                <th>Статус качества</th>
                <th>Assay (%)</th>
                <th>Влажность (%)</th>
                <th>Срок годности</th>
              </tr>
            </thead>
            <tbody>
              {lots.map((l) => (
                <tr key={l.id}>
                  <td><strong>{l.internal_lot}</strong></td>
                  <td>{l.material_code} — {l.material_name}</td>
                  <td>{l.quality_status}</td>
                  <td>{l.coa.assay_percent}</td>
                  <td>{l.coa.moisture_percent}</td>
                  <td>{l.expiry_date.slice(0, 10)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Тарные места (Handling Units / GS1 SSCC)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Код HU</th>
                <th>SSCC</th>
                <th>Материал</th>
                <th>Остаток (кг)</th>
                <th>Зона хранения</th>
              </tr>
            </thead>
            <tbody>
              {hus.map((hu) => (
                <tr key={hu.id}>
                  <td><strong>{hu.hu_code}</strong></td>
                  <td>{hu.sscc || "—"}</td>
                  <td>{hu.material_code}</td>
                  <td>{(hu.quantity_mg / 1_000_000).toFixed(3)}</td>
                  <td>{hu.storage_zone}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Автоматический подбор по FEFO (First Expired, First Out)</h3>
        <form onSubmit={handleFEFO} className="inline-form">
          <label>
            Код материала:
            <input value={materialCode} onChange={(e) => setMaterialCode(e.target.value)} required />
          </label>
          <label>
            Потребность (мг):
            <input type="number" value={requiredMg} onChange={(e) => setRequiredMg(e.target.value)} required />
          </label>
          <button type="submit" className="btn-primary">Подобрать по FEFO</button>
        </form>
        {fefo && (
          <div className="table-wrap" style={{ marginTop: "0.75rem" }}>
            <table className="data-table">
              <thead>
                <tr>
                  <th>HU</th>
                  <th>Партия</th>
                  <th>Срок годности</th>
                  <th>К отбору (кг)</th>
                  <th>Доступно (кг)</th>
                </tr>
              </thead>
              <tbody>
                {fefo.items.map((it) => (
                  <tr key={it.hu_id}>
                    <td>{it.hu_code}</td>
                    <td>{it.internal_lot}</td>
                    <td>{it.expiry_date.slice(0, 10)}</td>
                    <td>{(it.allocated_mg / 1_000_000).toFixed(3)}</td>
                    <td>{(it.available_mg / 1_000_000).toFixed(3)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card">
        <h3>Перевод статуса качества партии (только роль QA, 21 CFR Part 11)</h3>
        {!isQA && <p className="note">Текущая сессия не обладает ролью QA. Для перевода статуса выполните вход под учётной записью QA.</p>}
        <form onSubmit={handleQAStatus} className="inline-form">
          <label>
            Партия:
            <select value={qaLotId} onChange={(e) => setQaLotId(e.target.value)}>
              {lots.map((l) => (
                <option key={l.id} value={l.id}>{l.internal_lot} ({l.quality_status})</option>
              ))}
            </select>
          </label>
          <label>
            Новый статус:
            <select value={qaStatus} onChange={(e) => setQaStatus(e.target.value as "APPROVED" | "REJECTED" | "QUARANTINE")}>
              <option value="APPROVED">APPROVED (Одобрено)</option>
              <option value="REJECTED">REJECTED (Забраковано)</option>
              <option value="QUARANTINE">QUARANTINE (Карантин)</option>
            </select>
          </label>
          <label>
            Обоснование:
            <input value={qaReason} onChange={(e) => setQaReason(e.target.value)} required />
          </label>
          <label>
            <input type="checkbox" checked={reauthConfirmed} onChange={(e) => setReauthConfirmed(e.target.checked)} />
            Повторная аутентификация подтверждена
          </label>
          <button type="submit" className="btn-primary">Изменить статус QA</button>
        </form>
      </section>

      <section className="card">
        <h3>Прослеживаемость сырья (Genealogy)</h3>
        <form onSubmit={handleGenealogy} className="inline-form">
          <label>
            Номер серии:
            <input value={genealogyBatch} onChange={(e) => setGenealogyBatch(e.target.value)} placeholder="например, B2026-01" />
          </label>
          <label>
            Или внутренний номер партии:
            <input value={genealogyLotId} onChange={(e) => setGenealogyLotId(e.target.value)} placeholder="LOT-API-2026-01" />
          </label>
          <button type="submit" className="btn-secondary">Построить прослеживаемость</button>
        </form>
        {genealogy && (
          <div className="alert alert-ok" style={{ marginTop: "0.75rem" }}>
            <p><strong>Запрос:</strong> {genealogy.query_type} = {genealogy.query_id}</p>
            <p><strong>Связанные серии:</strong> {genealogy.related_batches.join(", ") || "—"} | <strong>Партии:</strong> {genealogy.related_lots.join(", ") || "—"} | <strong>HU:</strong> {genealogy.related_hus.join(", ") || "—"}</p>
          </div>
        )}
      </section>
    </div>
  );
}
