(() => {
  const selector = '[data-merqa-built-in-form]'
  const get = (node, hook) => node.querySelector('[data-merqa-form-' + hook + ']')

  function renderField(root, field, slot) {
    const template = root.querySelector('template[data-merqa-form-template="' + field.type + '"]')
    const fragment = template.content.cloneNode(true)
    const label = get(fragment, 'label')
    label.textContent = field.label
    get(fragment, 'help').textContent = field.help || ''
    const grouped = field.type === 'checkbox' || field.type === 'radio'
    if (grouped || field.type === 'select') {
      const option = get(fragment, 'option')
      const target = grouped ? get(fragment, 'options') : get(fragment, 'control')
      for (const value of field.options) {
        const node = option.content.cloneNode(true)
        get(node, 'option-label').textContent = value
        const input = grouped ? get(node, 'control') : node.querySelector('option')
        input.value = value
        if (grouped) {
          input.name = field.key
          input.required = field.required && field.type === 'radio'
        }
        target.append(node)
      }
    }
    if (!grouped) {
      const input = get(fragment, 'control')
      input.name = field.key
      input.required = field.required
      input.id = 'form-field-' + crypto.randomUUID()
      const wrapper = label.closest('label')
      if (wrapper) wrapper.htmlFor = input.id
      if (field.placeholder) input.placeholder = field.placeholder
    }
    slot.append(fragment)
  }

  async function bind(root) {
    if (root.dataset.bound === root.dataset.id) return
    root.dataset.bound = root.dataset.id
    const form = root.querySelector('form')
    const status = get(root, 'status')
    const submit = get(root, 'submit')
    const url = '/api/storefront/v1/forms/' + encodeURIComponent(root.dataset.id)
    submit.disabled = true
    form.onsubmit = event => event.preventDefault()
    try {
      const response = await fetch(url, {cache: 'no-store'})
      if (response.status === 404) {
        form.hidden = true
        status.textContent = root.dataset.choose
        return
      }
      if (!response.ok) throw new Error()
      const {data} = await response.json()
      const slot = get(root, 'questions')
      slot.replaceChildren()
      for (const field of data.fields) renderField(root, field, slot)
      get(root, 'title').textContent = data.title
      form.hidden = false
      status.textContent = ''
      if (root.dataset.preview === 'true') return
      submit.disabled = false
      let previousValues, key
      form.onsubmit = async event => {
        event.preventDefault()
        if (submit.disabled) return
        const body = new FormData(form)
        const values = Object.create(null)
        for (const field of data.fields) {
          if (field.type === 'checkbox') values[field.key] = body.getAll(field.key)
          else if (field.type === 'consent') values[field.key] = body.has(field.key)
          else if (body.has(field.key)) values[field.key] = body.get(field.key)
        }
        submit.disabled = true
        try {
          const serialized = JSON.stringify(values)
          if (previousValues !== serialized) {
            key = crypto.randomUUID()
            previousValues = serialized
          }
          const proof = await window.MerqaChallenge.take('form')
          const result = await fetch(url + '/submissions', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify({revision: data.revision, values, proof, idempotency_key: key, website: form.querySelector('[data-honeypot]').value, locale: document.documentElement.lang})})
          if (result.status === 409) {
            status.textContent = root.dataset.refresh || 'This form has changed. Refresh the page and try again.'
            return
          }
          if (!result.ok) throw new Error()
          form.hidden = true
          status.textContent = data.success_message || root.dataset.success
        } catch {
          status.textContent = root.dataset.error
          submit.disabled = false
        }
      }
    } catch {
      form.hidden = true
      status.textContent = root.dataset.error
    }
  }

  function load() { document.querySelectorAll(selector).forEach(bind) }
  load()
  if (!window.merqaFormSectionsBound) {
    window.merqaFormSectionsBound = true
    document.addEventListener('merqa:section:load', load)
    document.addEventListener('shopify:section:load', load)
  }
})()
