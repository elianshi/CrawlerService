/** 由 contracts/events/analysis.schema.json 生成（scripts/gen-api.mjs）；勿手改。信封字段见 AnalysisEventEnvelope。 */
export type Envelope = {
    event_id: string,
    seq: number,
    type: string,
    tenant_id: string,
    subject: {
    kind: "analysis",
    id: string
  },
    occurred_at: string,
    data: Record<string, unknown>,
    trace_id: string
  }

export type AnalysisStarted = Envelope

export type ReconCompleted = Envelope

export type SamplingCompleted = Envelope

export type ProfileCompleted = Envelope

export type PlanDrafted = Envelope

export type DryRunCompleted = Envelope

export type PlanRepaired = Envelope

export type Ready = Envelope

export type Failed = Envelope

export type PlanDryRunCompleted = Envelope

export type PlanUpdated = Envelope

export type PlanApproved = Envelope

export type AnalysisEventEnvelope = AnalysisStarted | ReconCompleted | SamplingCompleted | ProfileCompleted | PlanDrafted | DryRunCompleted | PlanRepaired | Ready | Failed | PlanDryRunCompleted | PlanUpdated | PlanApproved
