import { Server } from '@/components/icons'
import { stationFold } from '@/components/launch/station-fold'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { mainServer, type Host } from '@/lib/types'
import { gib } from '@/routes/settings/room'

const automatic = 'automatic'

/** Why a launch cannot name this machine now, or what room it has. */
function machineState(machine: Host): { free?: string; refused?: string } {
  if (machine.link !== 'connected') return { refused: 'Unreachable' }
  if (!machine.home_allowed) return { refused: 'Off for your sessions' }
  if (machine.takes_none) return { refused: 'Takes none now' }
  const report = machine.report
  return { free: report && `${report.cpu_count} CPUs, ${gib(report.mem_available_bytes)} free` }
}

/** The machines a launch may name: those a super admin turned on. */
export const launchMachines = (machines: Host[]) => machines.filter((machine) => machine.mode === 'on' || machine.mode === 'named')

/** Where the session runs. Automatic, '', is the place with the most room. */
export function MachinePicker({ machines, mainName, value, onChange, disabled }: {
  machines: Host[]
  mainName: string
  value: string
  onChange: (id: string) => void
  disabled?: boolean
}) {
  const chosen = value === '' ? 'Automatic' : value === mainServer ? mainName : machines.find((machine) => machine.id === value)?.name ?? value
  return (
    <Select value={value || automatic} onValueChange={(id) => onChange(id === automatic ? '' : id)} disabled={disabled}>
      {/* On a wrapper, since a trigger takes the tooltip's open state as its own. */}
      <Tooltip content={`Machine: ${chosen}`}>
        <span className="flex min-w-0">
          <SelectTrigger look="pill" aria-label="Machine" fold={stationFold.machine} className="coarse:min-w-11 coarse:justify-center">
            <Server aria-hidden className="size-3.5" />
            <span className={stationFold.machine}><SelectValue>{chosen}</SelectValue></span>
          </SelectTrigger>
        </span>
      </Tooltip>
      <SelectContent className="w-80 max-w-[calc(100vw-16px)]">
        <SelectItem value={automatic} textValue="Automatic" description="The machine with the most room.">Automatic</SelectItem>
        <SelectItem value={mainServer} textValue={mainName}>{mainName}</SelectItem>
        {machines.map((machine) => {
          const { free, refused } = machineState(machine)
          return <SelectItem key={machine.id} value={machine.id} textValue={machine.name} disabled={refused !== undefined} detail={refused ?? free}>{machine.name}</SelectItem>
        })}
      </SelectContent>
    </Select>
  )
}
