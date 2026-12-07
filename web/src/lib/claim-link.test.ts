import { parseClaim, parseJoin } from '@/lib/claim-link'

const id = 'abcdefghijklmnopqrstuvwxyz'

describe('parseClaim', () => {
  const secret = 'abcdefghijk23456'

  it('reads the code and the edge from a claim link', () => {
    expect(parseClaim(`aether://claim?edge=https%3A%2F%2Fedge.example.test%3A8443&server=${id}#${secret}`)).toEqual({
      code: `${id}-${secret}`,
      edge: 'https://edge.example.test:8443',
    })
  })

  it('reads the edge in the form edgeproto.Origin gives it', () => {
    expect(parseClaim(`aether://claim?edge=${encodeURIComponent('HTTPS://Edge.example.test/')}&server=${id}#${secret}`)?.edge).toBe('https://edge.example.test')
  })

  it('reads a bare code in any case', () => {
    expect(parseClaim(` ${id.toUpperCase()}-${secret.toUpperCase()} `)).toEqual({ code: `${id}-${secret}` })
  })

  it('refuses anything else', () => {
    for (const text of [
      `${id}-secret`,
      `https://edge.example.test/claim/${id}#${secret}`,
      `cloudfield://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`,
      `aether://claim?server=${id}#${secret}`,
      `aether://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}#secret`,
      `aether://claim?edge=https%3A%2F%2Fedge.example.test&server=${encodeURIComponent(`${id.slice(1)};touch /tmp/x;#`)}#${secret}`,
      `${id};touch /tmp/x;#-${secret}`,
      `aether://claim?edge=https%3A%2F%2Fx.test%26calc%26rem&server=${id}#${secret}`,
      `aether://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}&x=1#${secret}`,
      `aether://claim/x?edge=https%3A%2F%2Fedge.example.test&server=${id}#${secret}`,
      `aether://claim?edge=http%3A%2F%2Fedge.example.test&server=${id}#${secret}`,
    ]) {
      expect(parseClaim(text)).toBeNull()
    }
  })
})

describe('parseJoin', () => {
  const secret = 'abcdefghijk23456'

  it('reads the edge, ids and secret from either join link, and nothing else', () => {
    const named = { edge: 'https://edge.example.test', server: id, invitation: 'inv-7k2m9q4xbd', secret }
    expect(parseJoin(` https://edge.example.test/join/${id}/inv-7k2m9q4xbd#${secret} `)).toEqual(named)
    expect(parseJoin(`aether://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`)).toEqual(named)
    expect(parseJoin(`cloudfield://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`)).toEqual(named)
    expect(parseJoin(`https://Edge.example.test:443/join/${id}/inv-7k2m9q4xbd#${secret}`)).toEqual({ ...named, edge: 'https://edge.example.test:443' })
    expect(parseJoin(`http://127.0.0.1:8080/join/${id}/inv-7k2m9q4xbd#${secret}`)).toEqual({ ...named, edge: 'http://127.0.0.1:8080' })
    expect(parseJoin(`aether://join?edge=http%3A%2F%2F127.0.0.1%3A8080&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`)).toEqual({ ...named, edge: 'http://127.0.0.1:8080' })
    for (const text of [
      `https://edge.example.test/join/${id}/inv-7k2m9q4xbd`,
      `https://edge.example.test/join/${id}/inv-7k2m9q4xbd#secret`,
      `https://edge.example.test/join/srv/inv-7k2m9q4xbd#${secret}`,
      `https://edge.example.test/join/${id}/inv_1#${secret}`,
      `https://edge.example.test/join/${id}/inv-7k2m9q4xbd?x#${secret}`,
      `https://edge.example.test/join/x/../${id}/inv-7k2m9q4xbd#${secret}`,
      `aether://join?edge=https%3A%2F%2Fedge.example.test&server=${id}#${secret}`,
      `aether://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd&x=1#${secret}`,
      `aether://join?edge=https%3A%2F%2Fuser%40edge.example.test%2Fx&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`,
      `https://edge.example.test/claim/${id}#${secret}`,
      `http://edge.example.test/join/${id}/inv-7k2m9q4xbd#${secret}`,
      `https://edge.example.test:0/join/${id}/inv-7k2m9q4xbd#${secret}`,
      `aether://join?edge=http%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#${secret}`,
      `${id}-${secret}`,
    ]) {
      expect(parseJoin(text)).toBeNull()
    }
  })

  // cloudfield is a .cmd on Windows, so a pasted command goes through
  // cmd.exe, which runs whatever follows an &.
  it('refuses a link whose pieces would end a command at &', () => {
    for (const text of [
      `https://edge.example.test/join/${id}/inv-1#a&calc&rem`,
      `https://x.test&calc&rem/join/${id}/inv-1#${secret}`,
      `aether://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=x%26calc%26rem#${secret}`,
      `aether://join?edge=https%3A%2F%2Fx.test%26calc%26rem&server=${id}&invitation=inv-1#${secret}`,
    ]) {
      expect(parseJoin(text)).toBeNull()
    }
  })
})
