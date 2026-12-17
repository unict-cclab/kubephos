// Avatars KubePhos draws from a random seed of 16 hexadecimal digits: a small pixel-art
// portrait of a person, with its own skin, hair, face and shirt, in soft colors that sit
// well with the interface. Only the seed is stored, so the same seed always draws the
// same portrait.

export const avatarSeedPattern = /^[0-9a-f]{16}$/

// The portrait is drawn on a grid of avatarGrid × avatarGrid pixels.
export const avatarGrid = 14

export function randomAvatarSeed(): string {
  const bytes = new Uint8Array(8)
  crypto.getRandomValues(bytes)
  return [...bytes].map(byte => byte.toString(16).padStart(2, '0')).join('')
}

export interface AvatarPixel {
  x: number
  y: number
  color: string
}

export interface AvatarDesign {
  background: string
  pixels: AvatarPixel[]
}

type Part = 'skin' | 'shadow' | 'hair' | 'eye' | 'brow' | 'blush' | 'frame' | 'lens' | 'shirt' | 'collar' | 'outline'
type Cells = Array<[number, number]>

// A row of pixels from x1 to x2, both included.
const row = (y: number, x1: number, x2: number): Cells => Array.from({length: x2 - x1 + 1}, (_, index) => [x1 + index, y])

// The left half of each part; the right half mirrors it, except for a side parting.
const face: Cells = [...row(4, 4, 6), ...row(5, 4, 6), ...row(6, 4, 6), ...row(7, 4, 6), ...row(8, 4, 6), ...row(9, 5, 6)]
const neck: Cells = [[6, 10]]
const ears: Cells = [[3, 6]]
const shoulders: Cells = [...row(11, 3, 6), ...row(12, 2, 6), ...row(13, 1, 6)]
const hairstyles: Cells[] = [
  [...row(2, 5, 6), ...row(3, 4, 6)],                                                     // cropped
  [...row(2, 5, 6), ...row(3, 4, 6), [3, 3], [3, 4], [3, 5]],                             // short
  [...row(2, 5, 6), ...row(3, 4, 6), [3, 3], [3, 4], [3, 5], [3, 6], [3, 7], [3, 8], [3, 9], [3, 10], [2, 9], [2, 10]], // long
  [...row(2, 5, 6), ...row(3, 4, 6), [3, 3], [3, 4], [6, 1], [6, 0], [5, 1]],             // bun
  [...row(2, 5, 6), ...row(3, 4, 6), [4, 1], [6, 1], [3, 3]],                             // spiky
  [...row(1, 4, 6), ...row(2, 3, 6), ...row(3, 2, 6), [2, 4], [3, 4], [2, 5], [2, 6], [2, 7], [3, 5]], // curly
  [[3, 5], [3, 6], [4, 3]],                                                               // bald
]
const sideParting: Cells = [[4, 4], [5, 4], [6, 4], [7, 4]]

// Glasses: a frame around each clear lens, with the eye behind it, a bridge over the nose
// and the arms over the ears.
const glassesFrame: Cells = [...row(5, 4, 5), ...row(7, 4, 5), [3, 6], [6, 6]]
const glassesLens: Cells = [[4, 6]]
const frames = ['220 15% 20%', '25 45% 30%', '355 60% 42%', '215 55% 40%', '45 10% 55%']

const skins = ['28 70% 86%', '27 60% 76%', '25 50% 65%', '22 45% 53%', '20 42% 41%', '18 40% 30%']
const hairs = ['25 20% 14%', '22 45% 24%', '26 50% 36%', '14 60% 38%', '42 70% 62%', '0 0% 72%']

// What a seed draws, in the order its generator decides it: changing the order would
// change every saved avatar.
interface AvatarTraits {
  collar: number
  hairstyle: number
  parting: boolean
  brow: boolean
  glasses: boolean
  blush: boolean
  beard: boolean
  skin: string
  hair: string
  shirtHue: number
  frame: string
}

function avatarTraits(seed: string): AvatarTraits {
  if (!avatarSeedPattern.test(seed)) throw new Error('Invalid avatar seed')
  const random = generator(seed)
  const pick = <T>(values: T[]) => values[Math.floor(random() * values.length)]
  const collar = Math.floor(random() * 3)
  const hairstyle = Math.floor(random() * hairstyles.length)
  const parting = hairstyle < 3 && random() < .3
  const brow = random() < .6
  const glasses = random() < .2
  const blush = random() < .35
  const beard = random() < .2
  const skin = pick(skins)
  const hair = pick(hairs)
  const shirtHue = Math.floor(random() * 360)
  return {collar, hairstyle, parting, brow, glasses, blush, beard, skin, hair, shirtHue, frame: pick(frames)}
}

// Seeds drawn at random whose portrait looks like the one of seed: the same skin, hair
// color and hairstyle, with other clothes and details. Random seeds fill in, should the
// search run out of draws.
export function similarAvatarSeeds(seed: string, count: number): string[] {
  const {skin, hair, hairstyle} = avatarTraits(seed)
  const found = new Set<string>()
  for (let draw = 0; draw < 50_000 && found.size < count; draw++) {
    const candidate = randomAvatarSeed()
    const traits = avatarTraits(candidate)
    if (candidate !== seed && traits.skin === skin && traits.hair === hair && traits.hairstyle === hairstyle) found.add(candidate)
  }
  while (found.size < count) found.add(randomAvatarSeed())
  return [...found]
}

export function avatarDesign(seed: string): AvatarDesign {
  const {collar, hairstyle, parting, brow, glasses, blush, beard, skin, hair, shirtHue, frame} = avatarTraits(seed)
  const parts = new Map<string, Part>()
  const put = (cells: Cells, part: Part, mirror = true) => {
    for (const [x, y] of cells) {
      parts.set(`${x},${y}`, part)
      if (mirror) parts.set(`${avatarGrid - 1 - x},${y}`, part)
    }
  }
  put(shoulders, 'shirt')
  if (collar === 1) put([[6, 11]], 'skin')
  if (collar === 2) put([[5, 11], [6, 11]], 'collar')
  put(neck, 'shadow')
  put(ears, 'skin')
  put(face, 'skin')
  put(hairstyles[hairstyle], 'hair')
  if (parting) put(sideParting, 'hair', false)
  if (brow) put([[5, 5]], 'brow')
  put([[5, 6]], 'eye')
  if (glasses) {
    put(glassesFrame, 'frame')
    put(glassesLens, 'lens')
  }
  if (blush) put([[4, 7]], 'blush')
  put([[6, 8]], 'shadow')
  if (beard) put([[4, 8], [5, 9], [6, 9]], 'hair')
  for (let y = 0; y < avatarGrid; y++) for (let x = 0; x < avatarGrid; x++) {
    if (parts.has(`${x},${y}`)) continue
    const neighbours = [[x - 1, y], [x + 1, y], [x, y - 1], [x, y + 1]].map(([nx, ny]) => parts.get(`${nx},${ny}`))
    if (neighbours.some(part => part && part !== 'outline')) parts.set(`${x},${y}`, 'outline')
  }
  const [skinHue, skinSaturation, skinLightness] = skin.split(' ').map(parseFloat)
  const colors: Record<Part, string> = {
    skin: `hsl(${skin})`,
    shadow: `hsl(${skinHue} ${skinSaturation}% ${skinLightness - 14}%)`,
    hair: `hsl(${hair})`,
    brow: `hsl(${hair.replace(/[\d.]+%$/, lightness => `${Math.max(10, parseFloat(lightness) - 18)}%`)})`,
    eye: 'hsl(220 30% 14%)',
    blush: 'hsl(350 40% 80%)',
    frame: `hsl(${frame})`,
    lens: 'hsl(195 70% 88%)',
    shirt: `hsl(${shirtHue} 28% 62%)`,
    collar: `hsl(${shirtHue} 24% 46%)`,
    outline: 'hsl(220 20% 18%)',
  }
  return {
    background: `hsl(${(shirtHue + 150) % 360} 18% 93%)`,
    pixels: [...parts].map(([key, part]) => {
      const [x, y] = key.split(',').map(Number)
      return {x, y, color: colors[part]}
    }),
  }
}

// A small generator of numbers in [0, 1), the same for the same seed (mulberry32).
function generator(seed: string): () => number {
  let state = parseInt(seed.slice(0, 8), 16) ^ parseInt(seed.slice(8), 16)
  return () => {
    state = (state + 0x6d2b79f5) | 0
    let value = Math.imul(state ^ (state >>> 15), 1 | state)
    value = (value + Math.imul(value ^ (value >>> 7), 61 | value)) ^ value
    return ((value ^ (value >>> 14)) >>> 0) / 4294967296
  }
}
