package domain

// Weapon is a hitscan weapon profile.
type Weapon struct {
	Name     string
	Damage   int32  // per pellet
	Range    int32  // sub-units
	Cooldown uint32 // ticks between shots
	Pellets  int    // rays per shot
	Spread   uint16 // aim units between adjacent pellets
}

// Weapon ids. A player can switch at any time; switching delays the next
// shot by SwitchDelay ticks.
const (
	WeaponRifle      uint8 = 0
	WeaponScattergun uint8 = 1
	WeaponLance      uint8 = 2
	SwitchDelay            = 12
)

// Weapons is indexed by weapon id.
var Weapons = [...]Weapon{
	WeaponRifle:      {Name: "rifle", Damage: ShotDamage, Range: ShotRange, Cooldown: FireCooldown, Pellets: 1},
	WeaponScattergun: {Name: "scattergun", Damage: 12, Range: 420 * SubPx, Cooldown: 40, Pellets: 5, Spread: 700},
	WeaponLance:      {Name: "lance", Damage: 70, Range: 1600 * SubPx, Cooldown: 70, Pellets: 1},
}

// Weapon selection rides in input buttons bits 5-6: 0 keeps the current
// weapon, 1..3 select weapon 0..2.
const (
	weaponShift     = 5
	BtnWeaponMask   = 3 << weaponShift
	FlagWeaponShift = 1 // weapon id in EntityState.Flags bits 1-2
	FlagWeaponMask  = 3 << FlagWeaponShift
)

// BtnSelect returns the button bits that select weapon w.
func BtnSelect(w uint8) uint8 { return (w + 1) << weaponShift }

// selectedWeapon decodes a selection from buttons; ok is false for "keep".
func selectedWeapon(buttons uint8) (uint8, bool) {
	sel := (buttons & BtnWeaponMask) >> weaponShift
	if sel == 0 || int(sel) > len(Weapons) {
		return 0, false
	}
	return sel - 1, true
}
