/*
 * Стандартный attributes-order учитывает вид директивы, поэтому @click
 * может оказаться после :disabled даже при alphabetical. Здесь сравниваем
 * смысловые имена без префиксов, как предписано стандартом проекта.
 * Spread и динамические аргументы являются границами сортировки: перенос
 * через них может изменить приоритет привязок и поведение компонента.
 */
function getAttributeName(attribute) {
  if (!attribute.directive) {
    return attribute.key.name;
  }

  const directive = attribute.key.name.name;
  const argument = attribute.key.argument;

  if (argument && argument.type !== 'VIdentifier') {
    return null;
  }

  if (directive === 'bind' || directive === 'on') {
    return argument?.name ?? null;
  }

  return `v-${directive}`;
}

export default {
  meta: {
    type: 'layout',
    fixable: 'code',
    schema: [],
    messages: {
      order: 'Расположите атрибуты по смысловому имени в алфавитном порядке.',
    },
  },
  create(context) {
    const sourceCode = context.sourceCode;

    function checkSegment(attributes) {
      const sorted = [...attributes].sort((left, right) => {
        return getAttributeName(left).localeCompare(
          getAttributeName(right),
          'en',
        );
      });

      if (attributes.every((attribute, index) => attribute === sorted[index])) {
        return;
      }

      context.report({
        node: attributes[0],
        messageId: 'order',
        fix(fixer) {
          return attributes.map((attribute, index) => {
            return fixer.replaceText(
              attribute,
              sourceCode.getText(sorted[index]),
            );
          });
        },
      });
    }

    return sourceCode.parserServices.defineTemplateBodyVisitor({
      VStartTag(node) {
        let segment = [];

        for (const attribute of node.attributes) {
          if (getAttributeName(attribute) === null) {
            checkSegment(segment);
            segment = [];
          } else {
            segment.push(attribute);
          }
        }

        checkSegment(segment);
      },
    });
  },
};
