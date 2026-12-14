import {expect, it} from 'vitest'
import {avatarDesign, avatarGrid, avatarSeedPattern, randomAvatarSeed} from './avatar'

it('draws random seeds of 16 hexadecimal digits', () => {
  const seeds = new Set(Array.from({length: 50}, randomAvatarSeed))
  expect(seeds.size).toBe(50)
  for (const seed of seeds) expect(seed).toMatch(avatarSeedPattern)
})

it('always draws the same portrait from the same seed, and different ones from others', () => {
  expect(avatarDesign('0123456789abcdef')).toEqual(avatarDesign('0123456789abcdef'))
  const portraits = new Set(Array.from({length: 100}, () => JSON.stringify(avatarDesign(randomAvatarSeed()).pixels)))
  expect(portraits.size).toBeGreaterThan(95)
})

it('draws a face with eyes, a neck and a shirt, inside the grid', () => {
  for (let index = 0; index < 200; index++) {
    const {pixels} = avatarDesign(randomAvatarSeed())
    const colors = new Map(pixels.map(({x, y, color}) => [`${x},${y}`, color]))
    for (const {x, y} of pixels) {
      expect(x).toBeGreaterThanOrEqual(0)
      expect(x).toBeLessThan(avatarGrid)
      expect(y).toBeGreaterThanOrEqual(0)
      expect(y).toBeLessThan(avatarGrid)
    }
    const skin = colors.get('6,7')
    for (const eye of ['5,6', '8,6']) expect(colors.get(eye)).not.toBe(skin)
    expect(colors.get('6,10')).toBeDefined()
    expect(colors.get('1,13')).toBe(colors.get('12,13'))
  }
})

it('rejects anything that is not a seed', () => {
  expect(() => avatarDesign('javascript:alert(1)')).toThrow()
})
