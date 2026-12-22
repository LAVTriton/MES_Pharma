import { FormEvent, useCallback, useEffect, useState } from "react";
import { Principal } from "./api";
import { MasterRecipe, fetchRecipes } from "./stage2Api";
import {
  BatchOrder,
  Deviation,
  RBEReport,
  createBatch,
  executeEBRStep,
  fetchBatches,
  fetchDeviations,
  fetchRBEReport,
  releaseBatch,
  resolveDeviation,
  startBatch,
} from "./stage3Api";

interface Props {
  sessionJwt: string;
  principal: Principal | null;
}

export default function EBRPanel({ sessionJwt, principal }: Props) {
  const [batches, setBatches] = useState<BatchOrder[]>([]);
  const [recipes, setRecipes] = useState<MasterRecipe[]>([]);
  const [deviations, setDeviations] = useState<Deviation[]>([]);
  const [selectedBatchId, setSelectedBatchId] = useState<string>("");
  const [rbe, setRbe] = useState<RBEReport | null>(null);

  const [newBatchNumber, setNewBatchNumber] = useState<string>("BATCH-2026-002");
  const [newRecipeId, setNewRecipeId] = useState<string>("");
  const [newEquipmentId, setNewEquipmentId] = useState<string>("SC-01");
  const [newPlannedMg, setNewPlannedMg] = useState<string>("10000000");

  const [stepCode, setStepCode] = useState<string>("");
  const [ipcName, setIpcName] = useState<string>("");
  const [ipcValue, setIpcValue] = useState<string>("");
  const [ipcMin, setIpcMin] = useState<string>("");
  const [ipcMax, setIpcMax] = useState<string>("");
  const [verifierJwt, setVerifierJwt] = useState<string>("");

  const [capaText, setCapaText] = useState<string>("Проведено расследование CAPA, критического влияния на качество нет");
  const [resolutionAction, setResolutionAction] = useState<string>("Подтверждено соответствие спецификации");
  const [releaseReason, setReleaseReason] = useState<string>("Серия соответствует требованиям спецификации и GMP");

  const [message, setMessage] = useState<string>("");
  const [error, setError] = useState<string>("");

  const load = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [bList, rList, dList] = await Promise.all([
        fetchBatches(sessionJwt),
        fetchRecipes(sessionJwt),
        fetchDeviations(sessionJwt),
      ]);
      setBatches(bList);
      setRecipes(rList);
      setDeviations(dList);
      if (!newRecipeId && rList.length > 0) setNewRecipeId(rList[0].id);
      const activeId = selectedBatchId || (bList.length > 0 ? bList[0].id : "");
      if (activeId) {
        if (!selectedBatchId) setSelectedBatchId(activeId);
        const rep = await fetchRBEReport(sessionJwt, activeId);
        setRbe(rep);
        if (!stepCode && rep.pending_steps.length > 0) {
          setStepCode(rep.pending_steps[0]);
        }
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки данных eBR и отклонений");
    }
  }, [sessionJwt, selectedBatchId, newRecipeId, stepCode]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleCreateBatch(ev: FormEvent) {
    ev.preventDefault();
    setError("");
    setMessage("");
    try {
      const b = await createBatch(sessionJwt, {
        batch_number: newBatchNumber,
        recipe_id: newRecipeId,
        primary_equipment_id: newEquipmentId,
        planned_size_mg: Number(newPlannedMg),
      });
      setSelectedBatchId(b.id);
      setMessage("Создана производственная серия " + b.batch_number + " (статус " + b.status + ")");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка создания серии");
    }
  }

  async function handleStartBatch() {
    if (!selectedBatchId) return;
    setError("");
    setMessage("");
    try {
      const b = await startBatch(sessionJwt, selectedBatchId, "Запуск серии из интерфейса eBR");
      setMessage("Серия " + b.batch_number + " переведена в статус " + b.status);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Запуск серии заблокирован");
    }
  }

  async function handleExecuteStep(ev: FormEvent) {
    ev.preventDefault();
    if (!selectedBatchId || !stepCode) return;
    setError("");
    setMessage("");
    try {
      const ipcInputs =
        ipcName.trim() && ipcValue.trim()
          ? [
              {
                name: ipcName.trim(),
                numeric_value: Number(ipcValue),
                min: ipcMin.trim() ? Number(ipcMin) : undefined,
                max: ipcMax.trim() ? Number(ipcMax) : undefined,
                severity: "MAJOR",
              },
            ]
          : undefined;
      const res = await executeEBRStep(sessionJwt, selectedBatchId, {
        step_code: stepCode,
        ipc_inputs: ipcInputs,
        reason: "Выполнение технологического шага " + stepCode,
        reauth_confirmed: true,
        verifier_jwt: verifierJwt.trim() || undefined,
        verifier_reauth_confirmed: Boolean(verifierJwt.trim()),
      });
      setMessage(
        "Шаг " +
          res.step.step_code +
          " выполнен (IPC: " +
          (res.step.ipc_passed ? "в допуске" : "отклонение") +
          ", открыто отклонений: " +
          res.deviations.length +
          ")",
      );
      setStepCode("");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка выполнения шага eBR");
    }
  }

  async function handleResolveDeviation(devId: string) {
    setError("");
    setMessage("");
    try {
      const d = await resolveDeviation(sessionJwt, devId, {
        capa_justification: capaText,
        resolution_action: resolutionAction,
        reauth_confirmed: true,
      });
      setMessage("Отклонение " + d.deviation_number + " закрыто ролью QA (ЭП: " + d.resolution_signature_id?.slice(0, 8) + ")");
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка закрытия отклонения");
    }
  }

  async function handleReleaseBatch(decision: "RELEASED" | "REJECTED") {
    if (!selectedBatchId) return;
    setError("");
    setMessage("");
    try {
      await releaseBatch(sessionJwt, selectedBatchId, {
        decision,
        reason: releaseReason,
        reauth_confirmed: true,
      });
      setMessage("Решение QA по серии зафиксировано: " + decision);
      await load();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Выпуск серии заблокирован");
    }
  }

  if (!sessionJwt) {
    return <p className="note">Для работы с модулем «eBR Execution и RBE» выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  const isQA = principal?.roles.includes("qa") ?? false;

  return (
    <div className="panel-grid">
      {error && <div className="alert alert-error">{error}</div>}
      {message && <div className="alert alert-ok">{message}</div>}

      <section className="card">
        <h3>Производственные серии (eBR)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Серия</th>
                <th>Рецептура MBR</th>
                <th>Продукт</th>
                <th>Оборудование</th>
                <th>Статус</th>
                <th>Действие</th>
              </tr>
            </thead>
            <tbody>
              {batches.map((b) => (
                <tr key={b.id} className={b.id === selectedBatchId ? "row-selected" : ""}>
                  <td>{b.batch_number}</td>
                  <td>
                    {b.recipe_code} v{b.recipe_version}
                  </td>
                  <td>{b.product_name}</td>
                  <td>{b.primary_equipment_id}</td>
                  <td>{b.status}</td>
                  <td>
                    <button type="button" className="btn" onClick={() => setSelectedBatchId(b.id)}>
                      Выбрать
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Создание новой серии (только APPROVED MBR)</h3>
        <form className="form-grid" onSubmit={handleCreateBatch}>
          <label>
            Номер серии
            <input value={newBatchNumber} onChange={(e) => setNewBatchNumber(e.target.value)} required />
          </label>
          <label>
            Рецептура MBR
            <select value={newRecipeId} onChange={(e) => setNewRecipeId(e.target.value)} required>
              {recipes.map((r) => (
                <option key={r.id} value={r.id}>
                  {r.code} v{r.version_major}.{r.version_minor} ({r.status})
                </option>
              ))}
            </select>
          </label>
          <label>
            Основное оборудование
            <input value={newEquipmentId} onChange={(e) => setNewEquipmentId(e.target.value)} required />
          </label>
          <label>
            Плановый размер (мг)
            <input type="number" value={newPlannedMg} onChange={(e) => setNewPlannedMg(e.target.value)} required />
          </label>
          <button type="submit" className="btn">
            Создать серию eBR
          </button>
        </form>
      </section>

      {rbe && (
        <section className="card">
          <h3>Review by Exception (RBE) — {rbe.batch_number}</h3>
          <p>
            Статус: <strong>{rbe.batch_status}</strong> | Шагов: {rbe.completed_steps}/{rbe.total_steps} | Навесок:{" "}
            {rbe.completed_dispense_steps}/{rbe.total_dispense_steps} | Отклонений открыто: {rbe.open_deviations} (блокирующих:{" "}
            {rbe.open_blocking_deviations}) | Готовность к выпуску QA:{" "}
            <strong>{rbe.ready_for_release ? "ГОТОВА" : "ЗАБЛОКИРОВАНА"}</strong>
          </p>
          {rbe.blocking_reasons.length > 0 && (
            <ul>
              {rbe.blocking_reasons.map((reasonItem) => (
                <li key={reasonItem}>{reasonItem}</li>
              ))}
            </ul>
          )}

          {rbe.batch_status === "PLANNED" && (
            <button type="button" className="btn" onClick={() => void handleStartBatch()}>
              Запустить серию (проверка Line Clearance и готовности оборудования)
            </button>
          )}

          {rbe.batch_status === "IN_PROGRESS" && (
            <form className="form-grid" onSubmit={handleExecuteStep} style={{ marginTop: "1rem" }}>
              <label>
                Код очередного шага
                <input value={stepCode} onChange={(e) => setStepCode(e.target.value)} required />
              </label>
              <label>
                Параметр IPC (опционально)
                <input value={ipcName} onChange={(e) => setIpcName(e.target.value)} placeholder="Например, Средняя масса" />
              </label>
              <label>
                Значение IPC
                <input value={ipcValue} onChange={(e) => setIpcValue(e.target.value)} placeholder="500" />
              </label>
              <label>
                Мин / Макс IPC
                <div style={{ display: "flex", gap: "0.5rem" }}>
                  <input value={ipcMin} onChange={(e) => setIpcMin(e.target.value)} placeholder="min" />
                  <input value={ipcMax} onChange={(e) => setIpcMax(e.target.value)} placeholder="max" />
                </div>
              </label>
              <label>
                JWT второго лица (для критических шагов)
                <input value={verifierJwt} onChange={(e) => setVerifierJwt(e.target.value)} />
              </label>
              <button type="submit" className="btn">
                Выполнить шаг eBR с ЭП
              </button>
            </form>
          )}

          {isQA && (rbe.batch_status === "PENDING_QA_RELEASE" || rbe.batch_status === "IN_PROGRESS") && (
            <div style={{ marginTop: "1rem", display: "flex", gap: "0.75rem", flexWrap: "wrap", alignItems: "center" }}>
              <input
                value={releaseReason}
                onChange={(e) => setReleaseReason(e.target.value)}
                style={{ minWidth: "20rem" }}
                aria-label="Обоснование выпуска серии QA"
              />
              <button type="button" className="btn" onClick={() => void handleReleaseBatch("RELEASED")}>
                Выпустить серию (QA, ЭП RELEASED_BY)
              </button>
              <button type="button" className="btn" onClick={() => void handleReleaseBatch("REJECTED")}>
                Забраковать серию (QA)
              </button>
            </div>
          )}
        </section>
      )}

      <section className="card">
        <h3>Реестр отклонений (Deviations / CAPA)</h3>
        {isQA && (
          <div className="form-grid" style={{ marginBottom: "0.75rem" }}>
            <label>
              Обоснование CAPA (для закрытия QA)
              <input value={capaText} onChange={(e) => setCapaText(e.target.value)} />
            </label>
            <label>
              Корректирующее действие
              <input value={resolutionAction} onChange={(e) => setResolutionAction(e.target.value)} />
            </label>
          </div>
        )}
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Номер</th>
                <th>Серия / Шаг</th>
                <th>Критичность</th>
                <th>Статус</th>
                <th>Описание</th>
                <th>Действие QA</th>
              </tr>
            </thead>
            <tbody>
              {deviations.map((d) => (
                <tr key={d.id}>
                  <td>{d.deviation_number}</td>
                  <td>
                    {d.batch_number} / {d.step_code}
                  </td>
                  <td>{d.severity}</td>
                  <td>{d.status}</td>
                  <td>{d.description}</td>
                  <td>
                    {d.status === "OPEN" && isQA ? (
                      <button type="button" className="btn" onClick={() => void handleResolveDeviation(d.id)}>
                        Закрыть (QA + ЭП)
                      </button>
                    ) : (
                      d.resolution_signature_id?.slice(0, 8) ?? "—"
                    )}
                  </td>
                </tr>
              ))}
              {deviations.length === 0 && (
                <tr>
                  <td colSpan={6}>Отклонения не зарегистрированы.</td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
