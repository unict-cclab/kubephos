import './ClusterMark.css'

type Point = [number, number]

// A machine: a server face, with a drive bay and a status light.
function Machine({at: [x, y], width, height}: {at: Point; width: number; height: number}) {
  return <g transform={`translate(${x - width / 2} ${y - height / 2})`}>
    <rect className="cluster-glyph-machine" width={width} height={height} rx={1.3} />
    <path className="cluster-glyph-cut" d={`M${width * .24} ${height / 2}H${width * .56}`} />
    <circle className="cluster-glyph-light" cx={width * .76} cy={height / 2} r={.7} />
  </g>
}

// The KubePhos cluster glyph, on a 24 × 24 grid: a cluster is linked machines inside the
// dashed boundary of their cluster; a multi cluster environment is two linked clusters.
export function ClusterGlyph({multi = false}: {multi?: boolean}) {
  if (multi) {
    return <g className="cluster-glyph">
      <path className="cluster-glyph-line" d="M10.6 12H13.4" />
      {[6, 18].map(x => <g key={x}>
        <rect className="cluster-glyph-boundary" x={x - 4.6} y={3.5} width={9.2} height={17} rx={3} />
        <Machine at={[x, 9.4]} width={5.8} height={4.2} />
        <Machine at={[x, 14.6]} width={5.8} height={4.2} />
      </g>)}
    </g>
  }
  const machines: Point[] = [[12, 7.4], [7.3, 15.8], [16.7, 15.8]]
  return <g className="cluster-glyph">
    <rect className="cluster-glyph-boundary" x={1.4} y={1.4} width={21.2} height={21.2} rx={5} />
    <path className="cluster-glyph-line" d="M12 7.4L7.3 15.8H16.7Z" />
    {machines.map(point => <Machine key={point.join()} at={point} width={7.6} height={5.2} />)}
  </g>
}

// One machine of a cluster, on the same grid.
export function NodeGlyph() {
  return <g className="cluster-glyph"><Machine at={[12, 12]} width={15} height={10} /></g>
}

// The mark of a cluster page: the glyph on a tile in the brand color, like the sidebar "K".
export function ClusterMark({multi = false}: {multi?: boolean}) {
  return <span className="cluster-mark" aria-hidden="true">
    <svg viewBox="0 0 24 24" role="presentation"><ClusterGlyph multi={multi} /></svg>
  </span>
}
