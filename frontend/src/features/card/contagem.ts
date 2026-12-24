/** "1 compra", "47 compras". */
export function contagemDeCompras(quantas: number): string {
  return quantas === 1 ? '1 compra' : `${quantas} compras`
}
