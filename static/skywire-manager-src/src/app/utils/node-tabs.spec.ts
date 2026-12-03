import { nodePaletteTabs, nodeTabsData } from './node-tabs';

const remote = '03' + 'b'.repeat(64);

const hasChat = (tabs: { label: string }[]) => tabs.some(t => t.label === 'node.tabs.chat');

describe('node tabs', () => {
  // The hypervisor reaches a remote visor's skychat over dmsg, so every
  // visor keeps its Chat tab.
  it('keeps the Chat tab for a remote visor', () => {
    expect(hasChat(nodeTabsData(remote, false))).toBeTrue();
    expect(hasChat(nodePaletteTabs(remote, false))).toBeTrue();
  });
});
