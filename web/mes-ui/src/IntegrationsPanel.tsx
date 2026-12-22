import { useCallback, useEffect, useState } from "react";
import {
  aggregateSerializationCodes,
  CertificateOfAnalysis,
  confirmBatchToERP,
  fetchERPOrders,
  fetchIntegrationEvents,
  fetchIntegrationStatus,
  fetchLIMSCoA,
  IntegrationEvent,
  IntegrationStatus,
  OrderCodesResult,
  orderSerializationCodes,
  ProductionOrder,
} from "./stage4Api";

interface Props {
  sessionJwt: string;
}

export default function IntegrationsPanel({ sessionJwt }: Props) {
  const [status, setStatus] = useState<IntegrationStatus | null>(null);
  const [orders, setOrders] = useState<ProductionOrder[]>([]);
  const [events, setEvents] = useState<IntegrationEvent[]>([]);
  const [lotNumber, setLotNumber] = useState("LOT-API-001");
  const [coa, setCoa] = useState<CertificateOfAnalysis | null>(null);
  const [gtin, setGtin] = useState("04601234567890");
  const [serBatch, setSerBatch] = useState("B-2026-041");
  const [serQty, setSerQty] = useState(3);
  const [sscc, setSscc] = useState("00046012345678900001");
  const [lastOrder, setLastOrder] = useState<OrderCodesResult | null>(null);
  const [info, setInfo] = useState("");
  const [error, setError] = useState("");

  const refresh = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [st, ev] = await Promise.all([
        fetchIntegrationStatus(sessionJwt),
        fetchIntegrationEvents(sessionJwt),
      ]);
      setStatus(st);
      setEvents(ev);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки статуса интеграций");
    }
  }, [sessionJwt]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  if (!sessionJwt) {
    return <p className="banner-warn">Для работы с интеграционным контуром выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  const handleLoadOrders = async () => {
    setError("");
    setInfo("");
    try {
      const list = await fetchERPOrders(sessionJwt);
      setOrders(list);
      setInfo("Синхронизировано производственных заказов ERP: " + list.length);
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки заказов ERP");
    }
  };

  const handleConfirmOrder = async (ord: ProductionOrder) => {
    setError("");
    setInfo("");
    try {
      const ack = await confirmBatchToERP(sessionJwt, {
        idempotency_key: "ui-bc-" + ord.order_id + "-" + Date.now(),
        order_id: ord.order_id,
        batch_number: ord.batch_number,
        product_code: ord.product_code,
        yield_mg: ord.planned_size_mg,
        decision: "RELEASED",
      });
      setInfo("Подтверждение серии передано в ERP: документ " + ack.erp_document_id + " (" + ack.status + ")");
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка передачи подтверждения в ERP");
    }
  };

  const handleFetchCoA = async () => {
    setError("");
    setInfo("");
    try {
      const res = await fetchLIMSCoA(sessionJwt, lotNumber);
      setCoa(res);
      setInfo("Получен сертификат анализа LIMS " + res.coa_number + " (" + res.decision + ")");
      await refresh();
    } catch (e) {
      setCoa(null);
      setError(e instanceof Error ? e.message : "Ошибка запроса CoA из LIMS");
    }
  };

  const handleOrderCodes = async () => {
    setError("");
    setInfo("");
    try {
      const res = await orderSerializationCodes(sessionJwt, {
        idempotency_key: "ui-ser-" + Date.now(),
        gtin,
        batch_number: serBatch,
        quantity: serQty,
      });
      setLastOrder(res);
      setInfo("Эмитировано кодов SGTIN: " + res.codes.length + " (заказ " + res.order_id + ")");
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка эмиссии кодов маркировки");
    }
  };

  const handleAggregate = async () => {
    if (!lastOrder || lastOrder.codes.length === 0) {
      setError("Сначала выполните эмиссию кодов SGTIN");
      return;
    }
    setError("");
    setInfo("");
    try {
      const res = await aggregateSerializationCodes(sessionJwt, {
        idempotency_key: "ui-agg-" + Date.now(),
        batch_number: lastOrder.batch_number,
        parent_sscc: sscc,
        container_level: "CASE",
        child_codes: lastOrder.codes.map((c) => c.sgtin),
      });
      setInfo("Агрегация выполнена: " + res.aggregated_count + " кодов в " + res.parent_sscc + " (" + res.document_id + ")");
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка агрегации кодов маркировки");
    }
  };

  return (
    <div style={{ display: "grid", gap: "1.25rem" }}>
      {error && <p className="banner-err">{error}</p>}
      {info && <p className="banner-ok">{info}</p>}

      <section className="card">
        <h3>Состояние интеграционного контура</h3>
        {status && (
          <div>
            <p>
              Среда: <strong>{status.env}</strong> | Режим: <strong>{status.mode}</strong>
              {status.hub_url ? " | Hub: " + status.hub_url : " (автономные симуляторы)"}
            </p>
            <table className="table">
              <thead>
                <tr><th>Система</th><th>Режим</th><th>Настроен</th><th>Состояние</th></tr>
              </thead>
              <tbody>
                {status.systems.map((s) => (
                  <tr key={s.system}>
                    <td>{s.system}</td>
                    <td>{s.mode}</td>
                    <td>{s.configured ? "Да" : "Нет"}</td>
                    <td>{s.state}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <section className="card">
        <h3>ERP / SAP EWM — производственные заказы и подтверждение выпуска</h3>
        <button className="btn" onClick={handleLoadOrders}>Загрузить заказы из ERP</button>
        {orders.length > 0 && (
          <table className="table" style={{ marginTop: "0.75rem" }}>
            <thead>
              <tr><th>Заказ</th><th>Серия</th><th>Продукт</th><th>Рецептура</th><th>Размер, мг</th><th>Статус</th><th>Действие</th></tr>
            </thead>
            <tbody>
              {orders.map((o) => (
                <tr key={o.order_id}>
                  <td>{o.order_id}</td>
                  <td>{o.batch_number}</td>
                  <td>{o.product_name}</td>
                  <td>{o.recipe_code}</td>
                  <td>{o.planned_size_mg}</td>
                  <td>{o.status}</td>
                  <td><button className="btn" onClick={() => void handleConfirmOrder(o)}>Подтвердить выпуск</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </section>

      <section className="card">
        <h3>LIMS — запрос сертификата анализа (CoA)</h3>
        <div style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap", alignItems: "center" }}>
          <input value={lotNumber} onChange={(e) => setLotNumber(e.target.value)} placeholder="Номер партии (например LOT-API-001 или LOT-OOS-999)" />
          <button className="btn" onClick={handleFetchCoA}>Запросить CoA</button>
        </div>
        {coa && (
          <div style={{ marginTop: "0.75rem" }}>
            <p>
              <strong>{coa.coa_number}</strong> | Партия: {coa.lot_number} | Активность: {coa.assay_percent}% | Влажность: {coa.moisture_percent}% | Решение ОКК: <strong>{coa.decision}</strong>
            </p>
            {coa.oos_reason && <p className="banner-err">Причина OOS: {coa.oos_reason}</p>}
          </div>
        )}
      </section>

      <section className="card">
        <h3>Сериализация и агрегация «Честный ЗНАК» / МДЛП (GS1)</h3>
        <div style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap", alignItems: "center" }}>
          <input value={gtin} onChange={(e) => setGtin(e.target.value)} placeholder="GTIN (14 цифр)" />
          <input value={serBatch} onChange={(e) => setSerBatch(e.target.value)} placeholder="Номер серии" />
          <input type="number" min={1} max={100} value={serQty} onChange={(e) => setSerQty(Number(e.target.value))} style={{ width: "80px" }} />
          <button className="btn" onClick={handleOrderCodes}>Эмиссия SGTIN</button>
          <input value={sscc} onChange={(e) => setSscc(e.target.value)} placeholder="SSCC короба" />
          <button className="btn" onClick={handleAggregate}>Агрегировать в SSCC</button>
        </div>
        {lastOrder && (
          <ul style={{ marginTop: "0.75rem" }}>
            {lastOrder.codes.map((c) => (
              <li key={c.sgtin}><code>{c.sgtin}</code> ({c.status})</li>
            ))}
          </ul>
        )}
      </section>

      <section className="card">
        <h3>Журнал обменов integration_events ({events.length})</h3>
        <table className="table">
          <thead>
            <tr><th>ID</th><th>Направление</th><th>Система</th><th>Операция</th><th>Статус</th><th>Сводка</th><th>Инициатор</th></tr>
          </thead>
          <tbody>
            {events.map((ev) => (
              <tr key={ev.id}>
                <td>{ev.id}</td>
                <td>{ev.direction}</td>
                <td>{ev.system}</td>
                <td>{ev.operation}</td>
                <td>{ev.status}</td>
                <td>{ev.summary}{ev.error_message ? " — " + ev.error_message : ""}</td>
                <td>{ev.actor_login}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}
