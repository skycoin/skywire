import { Node } from '../app.datatypes';
import { NodeSection } from '../services/node.service';

/** A visor of the hypervisor tree and the visors of the sub-hypervisor it runs, if any. */
export interface NodeTreeGroup {
  node: Node;
  children: Node[];
}

/**
 * Groups the sections of /api/visors-tree-summary as the visor list nests them: each visor of
 * this hypervisor with the visors of the sub-hypervisor it runs. The visors of a sub-hypervisor
 * with no row of its own stand alone.
 */
export function nodeTreeGroups(sections: NodeSection[]): NodeTreeGroup[] {
  if (!sections || sections.length === 0) {
    return [];
  }
  const subs = new Map<string, NodeSection>();
  sections.slice(1).forEach(s => subs.set(s.hypervisorPk, s));
  const groups: NodeTreeGroup[] = (sections[0].nodes || []).map(n => {
    const sub = subs.get(n.localPk);
    subs.delete(n.localPk);

    return { node: n, children: sub ? (sub.nodes || []).filter(c => c.localPk !== n.localPk) : [] };
  });
  subs.forEach(s => (s.nodes || []).forEach(n => groups.push({ node: n, children: [] })));

  return groups;
}

/** Every visor of the tree: the first section's visors and those of each sub-hypervisor. */
export function nodeTreeAll(sections: NodeSection[]): Node[] {
  return nodeTreeGroups(sections).reduce((all, g) => all.concat([g.node], g.children), [] as Node[]);
}
