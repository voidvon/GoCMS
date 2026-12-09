import type { CategoryItem } from "@/lib/api"

type CategoryTreeBase = Pick<CategoryItem, "id" | "parent_id" | "order_id">

export type CategoryNode<T extends CategoryTreeBase = CategoryItem> = T & {
  children: CategoryNode<T>[]
}

export type FlatCategory<T extends CategoryTreeBase = CategoryItem> = T & {
  depth: number
}

function sortCategories<T extends CategoryTreeBase>(left: CategoryNode<T>, right: CategoryNode<T>) {
  return left.order_id - right.order_id || left.id - right.id
}

export function buildCategoryTree<T extends CategoryTreeBase = CategoryItem>(categories: T[]) {
  const nodes = new Map<number, CategoryNode<T>>()
  const children = new Map<number, CategoryNode<T>[]>()

  categories.forEach((category) => {
    nodes.set(category.id, { ...category, children: [] })
  })

  categories.forEach((category) => {
    const node = nodes.get(category.id)
    if (!node) return
    if (category.parent_id > 0 && nodes.has(category.parent_id) && category.parent_id !== category.id) {
      const siblings = children.get(category.parent_id) ?? []
      siblings.push(node)
      children.set(category.parent_id, siblings)
    }
  })

  const roots = categories
    .filter((category) => category.parent_id <= 0 || !nodes.has(category.parent_id) || category.parent_id === category.id)
    .map((category) => nodes.get(category.id))
    .filter((node): node is CategoryNode<T> => Boolean(node))
  const visited = new Set<number>()

  function attach(node: CategoryNode<T>) {
    if (visited.has(node.id)) return
    visited.add(node.id)
    node.children = (children.get(node.id) ?? [])
      .filter((child) => !visited.has(child.id))
      .sort(sortCategories)
    node.children.forEach(attach)
  }

  roots.sort(sortCategories).forEach(attach)
  categories.forEach((category) => {
    const node = nodes.get(category.id)
    if (node && !visited.has(node.id)) {
      roots.push(node)
      attach(node)
    }
  })

  return roots.sort(sortCategories)
}

export function formatCategoryName(category: { id: number; name?: string; list_path?: string }) {
  const trimmed = (category.name || "").trim()
  if (trimmed) return trimmed
  const path = (category.list_path || "").trim()
  return path ? `${path} (#${category.id})` : `未命名栏目 #${category.id}`
}

export function flattenCategoryTree<T extends CategoryTreeBase = CategoryItem>(categories: T[], excludedID?: number) {
  const result: FlatCategory<T>[] = []

  function visit(nodes: CategoryNode<T>[], depth: number) {
    nodes.forEach((node) => {
      if (node.id === excludedID) return
      result.push({ ...node, depth })
      visit(node.children, depth + 1)
    })
  }

  visit(buildCategoryTree(categories), 0)
  return result
}
