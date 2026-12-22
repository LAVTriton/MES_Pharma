import { FormEvent, useCallback, useEffect, useState } from "react";
import {
  EquipmentItem,
  LogbookEntry,
  ReadinessResult,
  Room,
  checkEquipmentReadiness,
  fetchEquipment,
  fetchEquipmentLogbook,
  fetchRooms,
} from "./stage2Api";

interface Props {
  sessionJwt: string;
}

export default function EquipmentPanel({ sessionJwt }: Props) {
  const [rooms, setRooms] = useState<Room[]>([]);
  const [items, setItems] = useState<EquipmentItem[]>([]);
  const [selectedId, setSelectedId] = useState<string>("");
  const [batchNumber, setBatchNumber] = useState<string>("B2026-01");
  const [readiness, setReadiness] = useState<ReadinessResult | null>(null);
  const [logbook, setLogbook] = useState<LogbookEntry[]>([]);
  const [error, setError] = useState<string>("");

  const load = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [rList, eqList] = await Promise.all([fetchRooms(sessionJwt), fetchEquipment(sessionJwt)]);
      setRooms(rList);
      setItems(eqList);
      if (eqList.length > 0 && !selectedId) {
        setSelectedId(eqList[0].id);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки данных оборудования");
    }
  }, [sessionJwt, selectedId]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    if (!sessionJwt || !selectedId) return;
    void fetchEquipmentLogbook(sessionJwt, selectedId)
      .then(setLogbook)
      .catch((e) => setError(e instanceof Error ? e.message : "Ошибка чтения eLogbook"));
  }, [sessionJwt, selectedId]);

  async function handleCheckReadiness(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt || !selectedId) return;
    setError("");
    try {
      const res = await checkEquipmentReadiness(sessionJwt, selectedId, batchNumber.trim());
      setReadiness(res);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка проверки допуска");
    }
  }

  if (!sessionJwt) {
    return <p className="note">Для работы с модулем «Оборудование и помещения» выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  return (
    <div className="panel-grid">
      {error && <div className="alert alert-error">{error}</div>}

      <section className="card">
        <h3>Производственные помещения (ISA-95)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Код</th>
                <th>Наименование</th>
                <th>Класс чистоты</th>
                <th>Статус</th>
                <th>CHT до (UTC)</th>
                <th>Line Clearance</th>
              </tr>
            </thead>
            <tbody>
              {rooms.map((r) => (
                <tr key={r.id}>
                  <td>{r.code}</td>
                  <td>{r.name}</td>
                  <td>{r.clean_class}</td>
                  <td>{r.status}</td>
                  <td>{r.clean_hold_until ? new Date(r.clean_hold_until).toISOString().slice(0, 19) : "—"}</td>
                  <td>{r.cleared_for_batch || "Не оформлен"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Производственное оборудование (CHT/DHT, поверки, Line Clearance)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Код</th>
                <th>Наименование</th>
                <th>Помещение</th>
                <th>Статус</th>
                <th>CHT до (UTC)</th>
                <th>Поверка до (UTC)</th>
                <th>Line Clearance</th>
              </tr>
            </thead>
            <tbody>
              {items.map((eq) => (
                <tr
                  key={eq.id}
                  onClick={() => setSelectedId(eq.id)}
                  style={{ cursor: "pointer", background: eq.id === selectedId ? "rgba(37,99,235,0.08)" : undefined }}
                >
                  <td><strong>{eq.code}</strong></td>
                  <td>{eq.name}</td>
                  <td>{eq.room_id}</td>
                  <td>{eq.status}</td>
                  <td>{eq.clean_hold_until ? new Date(eq.clean_hold_until).toISOString().slice(0, 19) : "—"}</td>
                  <td>{eq.calibration_due_at ? new Date(eq.calibration_due_at).toISOString().slice(0, 10) : "Не требуется"}</td>
                  <td>{eq.cleared_for_batch || "Не оформлен"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      <section className="card">
        <h3>Проверка допуска к серии (Fail-Closed)</h3>
        <form onSubmit={handleCheckReadiness} className="inline-form">
          <label>
            Оборудование:
            <select value={selectedId} onChange={(e) => setSelectedId(e.target.value)}>
              {items.map((eq) => (
                <option key={eq.id} value={eq.id}>{eq.code} — {eq.name}</option>
              ))}
            </select>
          </label>
          <label>
            Номер серии:
            <input value={batchNumber} onChange={(e) => setBatchNumber(e.target.value)} required />
          </label>
          <button type="submit" className="btn-primary">Проверить допуск</button>
        </form>
        {readiness && (
          <div className={readiness.ready ? "alert alert-ok" : "alert alert-error"} style={{ marginTop: "0.75rem" }}>
            <strong>{readiness.ready ? "ДОПУСК РАЗРЕШЁН" : "ДОПУСК ЗАБЛОКИРОВАН (Fail-Closed)"}</strong> — оборудование {readiness.equipment_id}, серия {readiness.batch_number}
            {readiness.reasons && readiness.reasons.length > 0 && (
              <ul>
                {readiness.reasons.map((rs, idx) => <li key={idx}>{rs}</li>)}
              </ul>
            )}
          </div>
        )}
      </section>

      <section className="card">
        <h3>Неизменяемый электронный журнал eLogbook ({selectedId || "—"})</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>#</th>
                <th>Время (UTC)</th>
                <th>Событие</th>
                <th>Серия</th>
                <th>Статус</th>
                <th>Сотрудник</th>
              </tr>
            </thead>
            <tbody>
              {logbook.map((entry) => (
                <tr key={entry.seq}>
                  <td>{entry.seq}</td>
                  <td>{new Date(entry.occurred_at).toISOString().slice(0, 19)}</td>
                  <td>{entry.event_type}</td>
                  <td>{entry.batch_number || "—"}</td>
                  <td>{entry.old_status ? entry.old_status + " -> " + (entry.new_status ?? "") : (entry.new_status ?? "—")}</td>
                  <td>{entry.actor_login} ({entry.actor_role})</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
