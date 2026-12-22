import { FormEvent, useCallback, useEffect, useState } from "react";
import { MasterRecipe, PotencyResult, calculatePotency, fetchRecipes } from "./stage2Api";

interface Props {
  sessionJwt: string;
}

export default function RecipesPanel({ sessionJwt }: Props) {
  const [recipes, setRecipes] = useState<MasterRecipe[]>([]);
  const [selectedId, setSelectedId] = useState<string>("");
  const [targetActiveMg, setTargetActiveMg] = useState<string>("10000000");
  const [assayPercent, setAssayPercent] = useState<string>("98.5");
  const [moisturePercent, setMoisturePercent] = useState<string>("0.4");
  const [potencyBasis, setPotencyBasis] = useState<string>("ANHYDROUS");
  const [tolerancePct, setTolerancePct] = useState<string>("0.5");
  const [potencyResult, setPotencyResult] = useState<PotencyResult | null>(null);
  const [error, setError] = useState<string>("");

  const load = useCallback(async () => {
    if (!sessionJwt) return;
    setError("");
    try {
      const list = await fetchRecipes(sessionJwt);
      setRecipes(list);
      if (list.length > 0 && !selectedId) {
        setSelectedId(list[0].id);
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка загрузки рецептур MBR");
    }
  }, [sessionJwt, selectedId]);

  useEffect(() => {
    void load();
  }, [load]);

  async function handleCalc(ev: FormEvent) {
    ev.preventDefault();
    if (!sessionJwt || !selectedId) return;
    setError("");
    try {
      const res = await calculatePotency(sessionJwt, selectedId, {
        target_active_mg: Number(targetActiveMg),
        assay_percent: Number(assayPercent),
        moisture_percent: Number(moisturePercent),
        potency_basis: potencyBasis,
        tolerance_pct: Number(tolerancePct),
      });
      setPotencyResult(res);
    } catch (e) {
      setError(e instanceof Error ? e.message : "Ошибка расчёта компенсации активности АФС");
    }
  }

  if (!sessionJwt) {
    return <p className="note">Для работы с модулем «Рецептуры MBR» выполните вход в разделе «Безопасность и Audit Trail».</p>;
  }

  const activeRecipe = recipes.find((r) => r.id === selectedId) ?? recipes[0];

  return (
    <div className="panel-grid">
      {error && <div className="alert alert-error">{error}</div>}

      <section className="card">
        <h3>Версии мастер-рецептур (ISA-88 MBR)</h3>
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Код</th>
                <th>Продукт</th>
                <th>Лекарственная форма</th>
                <th>Версия</th>
                <th>Статус ISA-88</th>
                <th>Утвердил (QA)</th>
              </tr>
            </thead>
            <tbody>
              {recipes.map((r) => (
                <tr
                  key={r.id}
                  onClick={() => setSelectedId(r.id)}
                  style={{ cursor: "pointer", background: r.id === selectedId ? "rgba(37,99,235,0.08)" : undefined }}
                >
                  <td><strong>{r.code}</strong></td>
                  <td>{r.product_name}</td>
                  <td>{r.dosage_form}</td>
                  <td>v{r.version_major}.{r.version_minor}</td>
                  <td>{r.status}</td>
                  <td>{r.approved_by || "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>

      {activeRecipe && (
        <section className="card">
          <h3>Строительные блоки рецептуры {activeRecipe.code} v{activeRecipe.version_major}.{activeRecipe.version_minor}</h3>
          <div className="table-wrap">
            <table className="data-table">
              <thead>
                <tr>
                  <th>№</th>
                  <th>Код блока</th>
                  <th>Тип</th>
                  <th>Наименование</th>
                  <th>Материал</th>
                  <th>Номинал (мг)</th>
                  <th>Допуск (%)</th>
                  <th>4 глаза</th>
                </tr>
              </thead>
              <tbody>
                {activeRecipe.blocks.map((b) => (
                  <tr key={b.code}>
                    <td>{b.sequence}</td>
                    <td>{b.code}</td>
                    <td>{b.type}</td>
                    <td>{b.title}</td>
                    <td>{b.material_code || "—"}</td>
                    <td>{b.tolerance.nominal_mg || "—"}</td>
                    <td>{b.tolerance.tolerance_pct ?? "—"}</td>
                    <td>{b.tolerance.require_four_eyes ? "Да" : "Нет"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <section className="card">
        <h3>Калькулятор компенсации активности АФС (Potency Compensation)</h3>
        <form onSubmit={handleCalc} className="inline-form">
          <label>
            Целевая масса АФС (мг):
            <input type="number" value={targetActiveMg} onChange={(e) => setTargetActiveMg(e.target.value)} required />
          </label>
          <label>
            Содержание (Assay, %):
            <input type="number" step="0.01" value={assayPercent} onChange={(e) => setAssayPercent(e.target.value)} required />
          </label>
          <label>
            Влажность (Moisture, %):
            <input type="number" step="0.01" value={moisturePercent} onChange={(e) => setMoisturePercent(e.target.value)} required />
          </label>
          <label>
            Базис расчёта:
            <select value={potencyBasis} onChange={(e) => setPotencyBasis(e.target.value)}>
              <option value="ANHYDROUS">ANHYDROUS (на безводное вещество)</option>
              <option value="DRIED">DRIED (на сухое вещество)</option>
              <option value="AS_IS">AS_IS (как есть)</option>
            </select>
          </label>
          <label>
            Допуск (±%):
            <input type="number" step="0.05" value={tolerancePct} onChange={(e) => setTolerancePct(e.target.value)} required />
          </label>
          <button type="submit" className="btn-primary">Рассчитать навеску</button>
        </form>

        {potencyResult && (
          <div className="alert alert-ok" style={{ marginTop: "0.75rem" }}>
            <p><strong>Скорректированная масса:</strong> {potencyResult.compensated_mass_mg.toLocaleString("ru-RU")} мг ({(potencyResult.compensated_mass_mg / 1_000_000).toFixed(6)} кг)</p>
            <p><strong>Допустимые границы взвешивания:</strong> [{potencyResult.min_mass_mg.toLocaleString("ru-RU")} мг; {potencyResult.max_mass_mg.toLocaleString("ru-RU")} мг] (±{potencyResult.tolerance_mg.toLocaleString("ru-RU")} мг)</p>
            <p><strong>Коэффициент активности:</strong> {potencyResult.effective_potency_factor} | <strong>Формула для eBR:</strong> <code>{potencyResult.formula}</code></p>
          </div>
        )}
      </section>
    </div>
  );
}
