export function AIPBrand({ compact = false, className = "" }: { compact?: boolean; className?: string }) {
  return (
    <span className={`aip-brand ${className}`.trim()} aria-label="AIP 人-AI协作编程工具">
      <strong className="aip-brand__name">AIP</strong>
      {!compact && <span className="aip-brand__subtitle">人-AI协作编程工具</span>}
    </span>
  );
}
