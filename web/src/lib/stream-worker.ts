import { serve, type ToHost } from '@/lib/stream-host'

const handle = serve((message) => postMessage(message))
onmessage = (event: MessageEvent<ToHost>) => handle(event.data)
