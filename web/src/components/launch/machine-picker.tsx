import { useState } from 'react'
import { Server } from '@/components/icons'
import { stationFold } from '@/components/launch/station-fold'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import { api } from '@/lib/api'
import { mainServer, type Host, type ServerCapacity } from '@/lib/types'
import { gib } from '@/routes/settings/room'
import { useStore } from '@/store'
import { loadMachines, machineName, takesNoneShort } from '@/store/machines'

const automatic = 'automatic'

const room = (cpus: number, memory: number) => `${cpus} CPUs, ${gib(memory)} memory free`

/** Why a launch cannot name this machine now, or what room it has. */
function machineState(machine: Host): { free?: string; refused?: string } {
  if (machine.link !== 'connected') return { refused: 'Unreachable' }
  if (!machine.home_allowed) return { refused: 'Off for your sessions' }
  if (machine.takes_none) return { refused: takesNoneShort(machine.takes_none) }
  const report = machine.report
  return { free: report && room(report.cpu_count, report.mem_available_bytes) }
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
  const [main, setMain] = useState<ServerCapacity>()
  // Figures move, so an opened list reads them again; one that cannot be read shows its last.
  const read = () => {
    void loadMachines(useStore, api).catch(() => {})
    void api.serverCapacity().then(setMain, () => {})
  }
  const selected = machines.find((machine) => machine.id === value)
  const chosen = value === '' ? 'Automatic' : value === mainServer ? mainName : selected ? machineName(selected, mainName) : value
  return (
    <Select value={value || automatic} onValueChange={(id) => onChange(id === automatic ? '' : id)} onOpenChange={(open) => open && read()} disabled={disabled}>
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
        <SelectItem value={mainServer} textValue={mainName} detail={main?.cpu_count && !main.memory_error ? room(main.cpu_count, main.memory_available_bytes) : undefined}>{mainName}</SelectItem>
        {machines.map((machine) => {
          const { free, refused } = machineState(machine)
          const name = machineName(machine, mainName)
          return <SelectItem key={machine.id} value={machine.id} textValue={name} disabled={refused !== undefined} detail={refused ?? free}>{name}</SelectItem>
        })}
      </SelectContent>
    </Select>
  )
}
