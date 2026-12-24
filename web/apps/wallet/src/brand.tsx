/** 标志：两个相扣的环，一个是 ML-DSA-44，一个是 SLH-DSA。与区块浏览器用同一个。 */
export function Mark({ size = 30 }: { size?: number }) {
  return (
    <svg aria-hidden width={size} height={(size * 2) / 3} viewBox="0 0 30 20" fill="none" strokeWidth="2.4">
      <circle cx="10" cy="10" r="7.4" className="stroke-mldsa" />
      <circle cx="20" cy="10" r="7.4" className="stroke-slhdsa" />
    </svg>
  );
}
