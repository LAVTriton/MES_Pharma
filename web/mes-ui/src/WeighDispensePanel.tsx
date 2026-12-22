import { FormEvent, useCallback, useEffect, useState } from "react";
import { HandlingUnit, MasterRecipe, fetchHandlingUnits, fetchRecipes } from "./stage2Api";
import { BatchOrder, DispenseRecord, executeDispense, fetchBatches, fetchDispenseRecords } from "./stage3Api";

interface Props {
  sessionJwt: string;
}

export default function WeighDispensePanel({ sessionJwt }: Props) {
  const [records, setRecords] = useState<DispenseRecord[]>([]);
  const [batches, setBatches] = useState<BatchOrder[]>([]);
  const [recipes, setRecipes] = useState<MasterRecipe[]>([]);
  const [hus, setHUs] = useState<HandlingUnit[]>([]);

  const [batchNumber, setBatchNumber] = useState<string>("");
  const [recipeId, setRecipeId] = useState<string>("");
  const [stepCode, setStepCode] = useState<string>("WD-API-01");
  const [huId, setHuId] = useState<string>("");
  const [scaleId, setScaleId] = useState<string>("SC-01");
  const [printerId, setPrinterId] = useState<string>("PR-01");
  const [verifierJwt, setVerifierJwt] = useState<string>("");
  const [reason, setReason] = useState<string>("Плановая навеска компонента по eBR");
  const [lastZpl, setLastZpl] = useState<string>("");
  const [message, setMessage] = useState<string>("");
  const [error, setError] = useState<string>("");

  const load = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [recList, batchList, mbrList, huList] = await Promise.all([
        fetchDispenseRecords(sessionJwt),
        fetchBatches(sessionJwt),
        fetchRecipes(sessionJwt),
        fetchHandlingUnits(sessionJwt),
      ]);
      setRecords(recList);
      setBatches(batchList);
      setRecipes(mbrList);
      setHUs(huList);
      if (!batchNumber && batchList.length > 0) setBatchNumber(batchList[0].batch_number);
      if (!recipeId && mbrList.length > 0) setRecipeId(mbrList[0].id);
      if (!huId && huList.length > 0) setHuId(huList[0].id);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки данных модуля Weigh & Dispense");
    }
  }, [sessionJwt, batchNumber, recipeId, huId]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleDispense(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt) return;
    setError("");
    setMessage("");
    try {
      const rec = await executeDispense(sessionJwt, {
        batch_number: batchNumber,
        recipe_id: recipeId,
        step_code: stepCode,
        hu_id: huId,
        scale_id: scaleId,
        printer_id: printerId,
        reason,
        reauth_confirmed: true,
        verifier_jwt: verifierJwt.trim() || undefined,
        verifier_reauth_confirmed: Boolean(verifierJwt.trim()),
      });
      setLastZpl(rec.zpl_label);
      setMessage(
        "Навеска зафиксирована: " +
          rec.net_mg +
          " мг (допуск [" +
          rec.min_mg +
          ".." +
          rec.max_mg +
          "] мг), движение #" +
          rec.inventory_movement_seq +
          ", этикетка " +
          rec.label_job_id,
      );
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка выполнения операции дозирования");
    }
  }

  if (!sessionJwt) {
    return <p className="note">Для работы с модулем «Weigh &amp; Dispense» выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  return (
    <div className="panel-grid">
      {error && <div className="alert alert-error">{error}</div>}
      {message && <div className="alert alert-ok">{message}</div>}

      <section className="card">
        <h3>Выполнение навески с весов (Fail-Closed / Potency / FEFO / ZPL)</h3>
        <form className="form-grid" onSubmit={handleDispense}>
          <label>
            Номер серии
            <input value={batchNumber} onChange={(e) => setBatchNumber(e.target.value)} list="wd-batches" required />
            <datalist id="wd-batches">
              {batches.map((b) => (
                <option key={b.id} value={b.batch_number} />
              ))}
            </datalist>
          </label>
          <label>
            Мастер-рецептура (APPROVED MBR)
            <select value={recipeId} onChange={(e) => setRecipeId(e.target.value)} required>
              {recipes.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.code} v{r.version_major}.{r.version_minor} ({r.status})
                </option>
              ))}
            </select>
          </label>
          <label>
            Код шага дозирования
            <input value={stepCode} onChange={(e) => setStepCode(e.target.value)} required />
          </label>
          <label>
            Тарное место сырья (HU, FEFO)
            <select value={huId} onChange={(e) => setHuId(e.target.value)} required>
              {hus.map((h) => (
                <option key={h.id} value={h.id}>
                  {h.hu_code} — {h.material_code} ({h.quantity_mg} мг)
                </option>
              ))}
            </select>
          </label>
          <label>
            Весы (код оборудования)
            <input value={scaleId} onChange={(e) => setScaleId(e.target.value)} required />
          </label>
          <label>
            Принтер этикеток ZPL
            <input value={printerId} onChange={(e) => setPrinterId(e.target.value)} required />
          </label>
          <label>
            JWT второго лица («четыре глаза», для АФС)
            <input
              value={verifierJwt}
              onChange={(e) => setVerifierJwt(e.target.value)}
              placeholder="Токен supervisor или qa"
            />
          </label>
          <label>
            Обоснование операции
            <input value={reason} onChange={(e) => setReason(e.target.value)} required />
          </label>
          <button type="submit" className="btn">
            Принять стабильный вес, списать сырьё и напечатать ZPL
          </button>
        </form>
      </section>

      {lastZpl && (
        <section className="card">
          <h3>Сформированная этикетка ZPL</h3>
          <pre style={{ whiteSpace: "pre-wrap", fontSize: "0.85rem" }}>{lastZpl}</pre>
        </section>
      )}

      <section className="card">
        <h3>Журнал навесок (append-only)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Серия</th>
                <th>Шаг</th>
                <th>Сырьё / Партия / HU</th>
                <th>Нетто (мг)</th>
                <th>Допуск (мг)</th>
                <th>Весы</th>
                <th>ЭП (исполнитель / контроль)</th>
                <th>Этикетка ZPL</th>
              </tr>
            </thead>
            <tbody>
              {records.map((r) => (
                <tr key={r.id}>
                  <td>{r.batch_number}</td>
                  <td>{r.step_code}</td>
                  <td>
                    {r.material_code} / {r.internal_lot} / {r.hu_code}
                  </td>
                  <td>{r.net_mg}</td>
                  <td>
                    {r.min_mg}..{r.max_mg}
                  </td>
                  <td>{r.scale_id}</td>
                  <td>
                    {r.performer_signature_id.slice(0, 8)}
                    {r.verifier_signature_id ? " + " + r.verifier_signature_id.slice(0, 8) : ""}
                  </td>
                  <td>{r.label_job_id}</td>
                </tr>
              ))}
              {records.length === 0 && (
                <tr>
                  <td colSpan={8}>Записи дозирования отсутствуют.</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
