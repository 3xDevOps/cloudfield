import { parseDelimited } from '@/routes/files/viewers/csv'

describe('parseDelimited', () => {
  it('splits rows and fields, with or without a final line break', () => {
    expect(parseDelimited('a,b\n1,2\n', ',', 10)).toEqual({ rows: [['a', 'b'], ['1', '2']], more: false })
    expect(parseDelimited('a,b\r\n1,', ',', 10)).toEqual({ rows: [['a', 'b'], ['1', '']], more: false })
  })

  it('keeps delimiters, line breaks and doubled quotes inside quotes', () => {
    expect(parseDelimited('"x, y","line\none","say ""hi"""\n', ',', 10).rows).toEqual([['x, y', 'line\none', 'say "hi"']])
  })

  it('splits on tabs for TSV and leaves commas alone', () => {
    expect(parseDelimited('a\tb,c\n', '\t', 10).rows).toEqual([['a', 'b,c']])
  })

  it('stops at the limit and says more rows follow', () => {
    expect(parseDelimited('1\n2\n3\n4\n', ',', 2)).toEqual({ rows: [['1'], ['2']], more: true })
    expect(parseDelimited('1\n2\n', ',', 2)).toEqual({ rows: [['1'], ['2']], more: false })
  })

  it('skips one byte order mark', () => {
    expect(parseDelimited('\uFEFF"id","name"\n', ',', 10).rows).toEqual([['id', 'name']])
  })
})
