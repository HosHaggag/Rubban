// RabbitMQ: the management console of each RabbitMQ in the cluster, signed in with the login the
// deployment was created with. The console itself is kept by consoles.js.
import { state, badge, el, get, post, readStore } from './kit.js';
import { consolePage } from './consoles.js';

const describePods = pods => (pods.total ? `${pods.ready}/${pods.total} pods ready` : 'no pods behind the Service');

export function rabbitmqPage() {
  const { context, namespace } = state;
  const scope = namespace === '*' ? 'all namespaces' : `namespace ${namespace}`;
  const target = instance => ({ context, namespace: instance.namespace, service: instance.service });
  return consolePage({
    id: 'rabbitmq',
    title: 'RabbitMQ',
    description: 'The management console, signed in with the login the deployment was created with.',
    emptyTitle: 'No RabbitMQ found',
    emptyText: `Rubban looks for Services that expose the RabbitMQ management port (15672, or a port named management or http-stats) in ${scope}. Install the management plugin, or pick another namespace or cluster.`,
    list: signal => get('/api/rabbitmq', { context, namespace }, { signal }).then(({ items }) => items),
    open: (instance, signal) => post('/api/rabbitmq/open', target(instance), { signal }),
    credentials: (instance, signal) => post('/api/rabbitmq/credentials', target(instance), { signal }),
    facts: instance => [
      badge(instance.kind, 'info'),
      instance.image ? el('span', { class: 'mono', text: instance.image }) : null,
      describePods(instance.pods),
      `management :${instance.port}${instance.scheme === 'https' ? ' (TLS)' : ''}`,
      instance.amqpPort ? `AMQP :${instance.amqpPort}` : null,
    ],
    chosen: readStore('rubban.rabbitmq.selected', {})[context], // where versions before 0.15 kept the choice
  });
}
