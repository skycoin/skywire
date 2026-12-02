import { Node } from '../app.datatypes';
import { nodeTreeAll, nodeTreeGroups } from './node-tree';

function node(pk: string): Node {
  const n = new Node();
  n.localPk = pk;

  return n;
}

describe('nodeTreeGroups', () => {
  it('nests a sub-hypervisor\'s visors under its row', () => {
    const groups = nodeTreeGroups([
      { hypervisorPk: 'hv', viaChain: [], nodes: [node('hv'), node('sub')] },
      { hypervisorPk: 'sub', viaChain: ['hv'], nodes: [node('sub'), node('far')] },
      { hypervisorPk: 'gone', viaChain: ['hv'], nodes: [node('lone')] },
    ]);
    expect(groups.map(g => g.node.localPk)).toEqual(['hv', 'sub', 'lone']);
    expect(groups[1].children.map(c => c.localPk)).toEqual(['far']);
  });

  it('lists every visor of the tree', () => {
    const all = nodeTreeAll([
      { hypervisorPk: 'hv', viaChain: [], nodes: [node('hv'), node('sub')] },
      { hypervisorPk: 'sub', viaChain: ['hv'], nodes: [node('sub'), node('far')] },
    ]);
    expect(all.map(n => n.localPk)).toEqual(['hv', 'sub', 'far']);
    expect(nodeTreeGroups([])).toEqual([]);
  });
});
