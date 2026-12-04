/** 验证码输入框的通用属性：数字键盘，并让密码管理器/系统知道这是一次性验证码。 */
export const codeFieldProps = { inputmode: 'numeric', autocomplete: 'one-time-code', maxlength: 7 } as const
