export type MapVertex = {id: string; label: string; detail?: string}
export type MapEdge = {from: string; to: string; latencyMicroseconds?: number; throughputMbps?: number; error?: string}

// Preserve both ends of names, which tend to differ at the end (app-1, app-2).
export const shortName = (name: string, length: number) => name.length <= length
  ? name
  : `${name.slice(0, Math.ceil((length - 1) / 2))}…${name.slice(name.length - Math.floor((length - 1) / 2))}`
// Beyond this many machines the drawing gets crowded; the table below still lists them.
export const maxMapVertices = 8
