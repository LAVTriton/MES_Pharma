import { useCallback, useEffect, useState } from "react";
import { BatchOrder, fetchBatches } from "./stage3Api";
import {
  AuditExportReport,
  BatchDossierSummary,
  DeviationGMPReport,
  fetchAuditExport,
  fetchBatchDossiers,
  fetchDeviationReport,
  fetchDossierHtml,
  fetchGenealogyReport,
  generateBatchDossier,
} from "./stage4Api";

interface Props {
  sessionJwt: string;
}

export default function ReportsPanel({ sessionJwt }: Props) {
  const [batches, setBatches] = useState<BatchOrder[]>([]);
  const [selectedBatchId, setSelectedBatchId] = useState("");
  const [dossiers, setDossiers] = useState<BatchDossierSummary[]>([]);
  const [dossierHtml, setDossierHtml] = useState("");
  const [genealogyJson, setGenealogyJson] = useState("");
  const [devReport, setDevReport] = useState<DeviationGMPReport | null>(null);
  const [auditReport, setAuditReport] = useState<AuditExportReport | null>(null);
  const [info, setInfo] = useState("");
  const [error, setError] = useState("");

  const refresh = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const [bList, dList] = await Promise.all([
        fetchBatches(sessionJwt),
        fetchBatchDossiers(sessionJwt),
      ]);
      setBatches(bList);
      setDossiers(dList);
      if (!selectedBatchId && bList.length > 0) {
        setSelectedBatchId(bList[0].id);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки данных отчётности");
    }
  }, [sessionJwt, selectedBatchId]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  if (!sessionJwt) {
    return <p className="banner-warn">Для формирования регламентных отчётов GMP выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  const handleGenerateDossier = async () => {
    if (!selectedBatchId) return;
    setError("");
    setInfo("");
    try {
      const d = await generateBatchDossier(sessionJwt, selectedBatchId);
      setInfo("Сформировано подписанное досье eBR для серии " + d.batch_number + " (SHA-256: " + d.payload_sha256.slice(0, 16) + "…)");
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка генерации досье eBR");
    }
  };

  const handlePreviewHtml = async (dossierId: string) => {
    setError("");
    try {
      const html = await fetchDossierHtml(sessionJwt, dossierId);
      setDossierHtml(html);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки печатной HTML-формы");
    }
  };

  const handleGenealogy = async () => {
    const batch = batches.find((b) => b.id === selectedBatchId);
    if (!batch) return;
    setError("");
    try {
      const rep = await fetchGenealogyReport(sessionJwt, batch.batch_number);
      setGenealogyJson(JSON.stringify(rep, null, 2));
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка отчёта прослеживаемости");
    }
  };

  const handleDeviations = async () => {
    setError("");
    try {
      const rep = await fetchDeviationReport(sessionJwt, selectedBatchId);
      setDevReport(rep);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка отчёта по отклонениям");
    }
  };

  const handleAuditExport = async () => {
    setError("");
    try {
      const rep = await fetchAuditExport(sessionJwt);
      setAuditReport(rep);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка экспорта Audit Trail");
    }
  };

  return (
    <div style={{ display: "grid", gap: "1.25rem" }}>
      {error && <p className="banner-err">{error}</p>}
      {info && <p className="banner-ok">{info}</p>}

      <section className="card">
        <h3>Формирование подписанного досье серии eBR и регламентных отчётов</h3>
        <div style={{ display: "flex", gap: "0.5rem", flexWrap: "wrap", alignItems: "center" }}>
          <select value={selectedBatchId} onChange={(e) => setSelectedBatchId(e.target.value)}>
            {batches.map((b) => (
              <option key={b.id} value={b.id}>{b.batch_number} — {b.product_name} ({b.status})</option>
            ))}
          </select>
          <button className="btn" onClick={handleGenerateDossier}>Сформировать досье eBR</button>
          <button className="btn" onClick={handleGenealogy}>Отчёт Genealogy</button>
          <button className="btn" onClick={handleDeviations}>Реестр отклонений</button>
          <button className="btn" onClick={handleAuditExport}>Экспорт Audit Trail</button>
        </div>
      </section>

      <section className="card">
        <h3>Архив подписанных досье eBR ({dossiers.length})</h3>
        <table className="table">
          <thead>
            <tr><th>Серия</th><th>Алгоритм</th><th>SHA-256</th><th>Сформировал</th><th>Audit #</th><th>Печатная форма</th></tr>
          </thead>
          <tbody>
            {dossiers.map((d) => (
              <tr key={d.id}>
                <td>{d.batch_number}</td>
                <td>{d.crypto_algorithm}</td>
                <td><code>{d.payload_sha256.slice(0, 16)}…</code></td>
                <td>{d.generated_by}</td>
                <td>#{d.audit_record_id}</td>
                <td><button className="btn" onClick={() => void handlePreviewHtml(d.id)}>Просмотр HTML</button></td>
              </tr>
            ))}
          </tbody>
        </table>
        {dossierHtml && (
          <iframe
            title="Печатная форма досье eBR"
            sandbox=""
            srcDoc={dossierHtml}
            style={{ width: "100%", height: "420px", border: "1px solid #cbd5e1", marginTop: "1rem", background: "#fff" }}
          />
        )}
      </section>

      {devReport && (
        <section className="card">
          <h3>Сводный отчёт по отклонениям и CAPA</h3>
          <p>
            Всего: <strong>{devReport.total_deviations}</strong> | Открыто: <strong>{devReport.open_deviations}</strong> | Закрыто: <strong>{devReport.closed_deviations}</strong> | Блокирующих: <strong>{devReport.open_blocking_deviations}</strong>
          </p>
          <p>SHA-256: <code>{devReport.payload_sha256}</code></p>
        </section>
      )}

      {auditReport && (
        <section className="card">
          <h3>Верифицированный экспорт Audit Trail</h3>
          <p>
            Целостность цепочки SHA-256: <strong>{auditReport.verification.valid ? "ПОДТВЕРЖДЕНА" : "НАРУШЕНА"}</strong> | Проверено записей: <strong>{auditReport.verification.checked_records}</strong> | Всего: <strong>{auditReport.total}</strong>
          </p>
          <p>SHA-256 экспорта: <code>{auditReport.payload_sha256}</code></p>
        </section>
      )}

      {genealogyJson && (
        <section className="card">
          <h3>Отчёт прослеживаемости (Genealogy)</h3>
          <pre style={{ maxHeight: "260px", overflow: "auto" }}>{genealogyJson}</pre>
        </section>
      )}
    </div>
  );
}
