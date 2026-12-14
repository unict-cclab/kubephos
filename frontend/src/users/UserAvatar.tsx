import {avatarDesign, avatarGrid, avatarSeedPattern} from './avatar'
import './users.css'

// The avatar a person picked, or the initial of the username when none is picked.
export function UserAvatar({username, avatar, className = 'avatar'}: {username: string; avatar?: string; className?: string}) {
  if (!avatar || !avatarSeedPattern.test(avatar)) return <span className={className} aria-hidden="true">{username.charAt(0)}</span>
  return <span className={`${className} avatar-drawn`} aria-hidden="true"><AvatarArt seed={avatar} /></span>
}

// One path per color, each pixel a unit square: crisp at any size.
export function AvatarArt({seed}: {seed: string}) {
  const design = avatarDesign(seed)
  const paths = new Map<string, string>()
  for (const {x, y, color} of design.pixels) paths.set(color, `${paths.get(color) ?? ''}M${x} ${y}h1v1h-1z`)
  return <svg viewBox={`0 0 ${avatarGrid} ${avatarGrid}`} shapeRendering="crispEdges" focusable="false">
    <rect width={avatarGrid} height={avatarGrid} fill={design.background} />
    {[...paths].map(([color, path]) => <path key={color} d={path} fill={color} />)}
  </svg>
}
