import { parseClaim, parseJoin } from '@/lib/claim-link'

const id = 'abcdefghijklmnopqrstuvwxyz'

describe('parseClaim', () => {
  const secret = 'abcdefghijk23456'

  it('reads the code and the edge from a cloudfield://claim link', () => {
    expect(parseClaim(`cloudfield://claim?edge=https%3A%2F%2Fedge.example.test%3A8443&server=${id}#${secret}`)).toEqual({
      code: `${id}-${secret}`,
      edge: 'https://edge.example.test:8443',
    })
  })

  it('reads a bare code in any case', () => {
    expect(parseClaim(` ${id.toUpperCase()}-${secret.toUpperCase()} `)).toEqual({ code: `${id}-${secret}` })
  })

  it('refuses anything else', () => {
    for (const text of [
      `${id}-secret`,
      `https://edge.example.test/claim/${id}#${secret}`,
      `other://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}#${secret}`,
      `cloudfield://claim?server=${id}#${secret}`,
      `cloudfield://join?edge=https%3A%2F%2Fedge.example.test&server=${id}#${secret}`,
      `cloudfield://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}#secret`,
      `cloudfield://claim?edge=https%3A%2F%2Fedge.example.test&server=${encodeURIComponent(`${id.slice(1)};touch /tmp/x;#`)}#${secret}`,
      `${id};touch /tmp/x;#-${secret}`,
    ]) {
      expect(parseClaim(text)).toBeNull()
    }
  })
})

describe('parseJoin', () => {
  it('reads the edge and ids from either join link, and nothing else', () => {
    const named = { edge: 'https://edge.example.test', server: id, invitation: 'inv-7k2m9q4xbd' }
    expect(parseJoin(` https://edge.example.test/join/${id}/inv-7k2m9q4xbd#secret `)).toEqual(named)
    expect(parseJoin(`cloudfield://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#secret`)).toEqual(named)
    expect(parseJoin(`https://Edge.example.test:443/join/${id}/inv-7k2m9q4xbd#secret`)).toEqual({ ...named, edge: 'https://edge.example.test:443' })
    expect(parseJoin(`http://127.0.0.1:8080/join/${id}/inv-7k2m9q4xbd#secret`)).toEqual({ ...named, edge: 'http://127.0.0.1:8080' })
    expect(parseJoin(`cloudfield://join?edge=http%3A%2F%2F127.0.0.1%3A8080&server=${id}&invitation=inv-7k2m9q4xbd#secret`)).toEqual({ ...named, edge: 'http://127.0.0.1:8080' })
    for (const text of [
      `https://edge.example.test/join/${id}/inv-7k2m9q4xbd`,
      `cloudfield://join?edge=https%3A%2F%2Fedge.example.test&server=${id}#secret`,
      `cloudfield://join?edge=https%3A%2F%2Fuser%40edge.example.test%2Fx&server=${id}&invitation=inv-7k2m9q4xbd#secret`,
      `https://edge.example.test/claim/${id}#secret`,
      `other://join?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#secret`,
      `cloudfield://claim?edge=https%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#secret`,
      `http://edge.example.test/join/${id}/inv-7k2m9q4xbd#secret`,
      `cloudfield://join?edge=http%3A%2F%2Fedge.example.test&server=${id}&invitation=inv-7k2m9q4xbd#secret`,
      `${id}-secret`,
    ]) {
      expect(parseJoin(text)).toBeNull()
    }
  })
})
